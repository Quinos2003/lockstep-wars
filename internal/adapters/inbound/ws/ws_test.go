package ws_test

import (
	"context"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Quinos2003/lockstep-wars/internal/adapters/inbound/ws"
	"github.com/Quinos2003/lockstep-wars/internal/adapters/outbound/entropy"
	"github.com/Quinos2003/lockstep-wars/internal/adapters/outbound/replayfs"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/relay"
)

func dial(t *testing.T, ctx context.Context, url string) *websocket.Conn {
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func read(t *testing.T, ctx context.Context, c *websocket.Conn) protocol.Message {
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m, err := protocol.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTwoClientsOverWebSocket(t *testing.T) {
	store, _ := replayfs.New(t.TempDir())
	svc := relay.New(relay.DefaultConfig(), store, log.Default(), entropy.Crypto{})
	srv := httptest.NewServer(&ws.Handler{Relay: svc, Log: log.Default()})
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	a := dial(t, ctx, srv.URL)
	defer a.CloseNow()
	b := dial(t, ctx, srv.URL)
	defer b.CloseNow()
	hello := func(c *websocket.Conn, name string) {
		if err := c.Write(ctx, websocket.MessageBinary, protocol.Encode(protocol.Hello{Room: "x", Name: name, Players: 2})); err != nil {
			t.Fatal(err)
		}
	}
	hello(a, "a")
	if w, ok := read(t, ctx, a).(protocol.Welcome); !ok || w.Slot != 0 {
		t.Fatalf("a: %+v", w)
	}
	hello(b, "b")
	if w, ok := read(t, ctx, b).(protocol.Welcome); !ok || w.Slot != 1 {
		t.Fatalf("b: %+v", w)
	}
	for _, c := range []*websocket.Conn{a, b} {
		st, ok := read(t, ctx, c).(protocol.Start)
		if !ok || len(st.Names) != 2 {
			t.Fatalf("start: %+v", st)
		}
	}
	if err := a.Write(ctx, websocket.MessageBinary, protocol.Encode(protocol.Input{Tick: 3, Data: sim.Command{Kind: sim.CmdStop, Units: []sim.EntityID{1}}.Encode()})); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // let the relay read the input
	for i := 0; i < 4; i++ {
		svc.Tick()
	}
	for want := uint32(0); want < 4; want++ {
		bd, ok := read(t, ctx, b).(protocol.Bundle)
		if !ok || bd.Tick != want {
			t.Fatalf("bundle %d: %+v", want, bd)
		}
		if want == 3 && len(bd.Inputs) != 1 {
			t.Fatalf("input missing from tick 3: %+v", bd)
		}
	}
}
