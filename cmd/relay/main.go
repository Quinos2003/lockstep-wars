// Command relay is the composition root for the lockstep relay server. It
// wires the relay service to the WebSocket adapter, the replay store and
// the entropy source, drives the room clock, and serves the browser client.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Quinos2003/lockstep-wars/internal/adapters/inbound/ws"
	"github.com/Quinos2003/lockstep-wars/internal/adapters/outbound/entropy"
	"github.com/Quinos2003/lockstep-wars/internal/adapters/outbound/replayfs"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/relay"
)

func main() {
	addr := flag.String("addr", envOr("ADDR", "127.0.0.1:8080"), "listen address")
	static := flag.String("static", envOr("STATIC_DIR", "client/dist"), "directory with the built browser client")
	replays := flag.String("replays", envOr("REPLAY_DIR", "replays"), "directory for replay files")
	origins := flag.String("origins", os.Getenv("ALLOWED_ORIGINS"), "comma-separated extra allowed WebSocket origins")
	delay := flag.Int("delay", 3, "input delay in ticks")
	// Each started room steps the sim in the background to seal its replay,
	// about 0.6 ms per tick for a busy six-player game: roughly 0.6% of a
	// core per room at 10 ticks/s. Size MAX_ROOMS to the cores deployed:
	// the default 256 needs about two dedicated cores; a shared-cpu-1x
	// machine should stay near 40.
	maxRooms := flag.Int("max-rooms", envInt("MAX_ROOMS", 256), "most rooms open at once")
	ipHeader := flag.String("client-ip-header", os.Getenv("CLIENT_IP_HEADER"), "header a trusted proxy sets to the client address (for example Fly-Client-IP)")
	flag.Parse()

	logger := log.New(os.Stderr, "relay ", log.LstdFlags|log.Lmicroseconds)
	store, err := replayfs.New(*replays)
	if err != nil {
		logger.Fatalf("replay dir: %v", err)
	}
	cfg := relay.DefaultConfig()
	cfg.InputDelay = uint8(*delay)
	cfg.MaxRooms = *maxRooms
	svc := relay.New(cfg, store, logger, entropy.Crypto{})

	var patterns []string
	if *origins != "" {
		patterns = strings.Split(*origins, ",")
	}
	mux := http.NewServeMux()
	mux.Handle("/ws", &ws.Handler{Relay: svc, Log: logger, OriginPatterns: patterns, ClientIPHeader: *ipHeader})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("/api/rooms", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(svc.Rooms())
	})
	mux.Handle("/", noCache(http.FileServer(http.Dir(*static))))

	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 16 << 10}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The room clock: one tick per 1/TickRate seconds for every room.
	go func() {
		t := time.NewTicker(time.Second / time.Duration(cfg.TickRate))
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				svc.Tick()
			}
		}
	}()

	go func() {
		logger.Printf("listening on %s, serving %s", *addr, *static)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	logger.Printf("shutting down, saving replays")
	svc.Shutdown()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// noCache keeps local development simple: rebuilt WASM is always fetched.
func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}
