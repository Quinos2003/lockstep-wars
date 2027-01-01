// Command relay is the composition root for the lockstep relay server. It
// wires the relay service to the WebSocket adapter, the replay store and
// the entropy source, drives the room clock, and serves the browser client.
package main

import (
	"context"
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

	"github.com/Quinos2003/lockstep-wars/internal/adapters/inbound/replayhttp"
	"github.com/Quinos2003/lockstep-wars/internal/adapters/inbound/rooms"
	"github.com/Quinos2003/lockstep-wars/internal/adapters/inbound/static"
	"github.com/Quinos2003/lockstep-wars/internal/adapters/inbound/ws"
	"github.com/Quinos2003/lockstep-wars/internal/adapters/outbound/entropy"
	"github.com/Quinos2003/lockstep-wars/internal/adapters/outbound/replayfs"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/relay"
)

func main() {
	addr := flag.String("addr", envOr("ADDR", "127.0.0.1:8080"), "listen address")
	staticDir := flag.String("static", envOr("STATIC_DIR", "client/dist"), "directory with the built browser client")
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
	// Room names are the only thing keeping a game private (anyone can
	// spectate a started room by name), so listing them is opt-in.
	roomsAPI := flag.Bool("rooms-api", os.Getenv("ROOMS_API") == "1", "serve /api/rooms, which lists every room name")
	replaysAPI := flag.Bool("replays-api", os.Getenv("REPLAYS_API") == "1", "serve /api/replays and /replays/{name}, which publish every saved match with player names")
	flag.Parse()

	logger := log.New(os.Stderr, "relay ", log.LstdFlags|log.Lmicroseconds)
	store, err := replayfs.New(*replays)
	if err != nil {
		logger.Fatalf("replay dir: %v", err)
	}
	// Keep the replay budget under the disk it lives on: pruning runs
	// after a save, so a full disk would make every save fail first.
	store.MaxBytes = int64(envInt("REPLAY_MAX_BYTES", replayfs.DefaultMaxBytes))
	cfg := relay.DefaultConfig()
	cfg.InputDelay = uint8(min(max(*delay, 1), protocol.MaxInputDelay))
	cfg.MaxRooms = *maxRooms
	svc := relay.New(cfg, store, logger, entropy.Crypto{})

	var patterns []string
	if *origins != "" {
		patterns = strings.Split(*origins, ",")
	}
	mux := http.NewServeMux()
	wsh := &ws.Handler{Relay: svc, Log: logger, OriginPatterns: patterns, ClientIPHeader: *ipHeader}
	mux.Handle("/ws", wsh)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	if *roomsAPI {
		// Rooms() takes the service lock; the handler builds it at most once
		// per second and serves every lobby tab from that copy.
		mux.Handle("/api/rooms", &rooms.Handler{List: func() any { return svc.Rooms() }, TTL: time.Second})
	}
	if *replaysAPI {
		(&replayhttp.Handler{Dir: *replays}).Register(mux)
	}
	mux.Handle("/", static.New(*staticDir))

	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 16 << 10}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The room clock: one tick per 1/TickRate seconds for every room. A
	// Ticker drops ticks when Tick runs long, which slows every match, so
	// a slow tick is logged (at most every 10 s).
	clockDone := make(chan struct{})
	go func() {
		defer close(clockDone)
		period := time.Second / time.Duration(cfg.TickRate)
		t := time.NewTicker(period)
		defer t.Stop()
		var warned time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				start := time.Now()
				svc.Tick()
				if d := time.Since(start); d > period/2 && time.Since(warned) > 10*time.Second {
					warned = time.Now()
					logger.Printf("slow tick: %v of a %v budget; lower MAX_ROOMS or add cores", d, period)
				}
			}
		}
	}()

	go func() {
		logger.Printf("listening on %s, serving %s", *addr, *staticDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	// Order matters: stop new connections and the clock first, so nobody
	// joins a room that is being closed; then the relay tells every client
	// and saves replays (the sealer is at most 100 ticks behind); then the
	// websocket connections, which http.Server.Shutdown leaves open, get a
	// moment to flush that message and are closed. Keep the total under the
	// platform's kill grace period.
	logger.Printf("shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	<-clockDone
	svc.Shutdown()
	flushCtx, cancelFlush := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelFlush()
	wsh.CloseAll(flushCtx)
	logger.Printf("replays saved, connections closed")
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
