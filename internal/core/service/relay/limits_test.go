package relay_test

import (
	"strings"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/relay"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

func newHarnessWith(t *testing.T, cfg relay.Config) *harness {
	h := newHarness(t)
	h.relay = relay.New(cfg, h.store, h.log, &counter{})
	return h
}

func decodeAll(t *testing.T, frames [][]byte) []protocol.Message {
	var out []protocol.Message
	for _, f := range frames {
		m, err := protocol.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func hello(h *harness, room, name, token string) *peer {
	p := &peer{}
	h.relay.HandleFrame(p, protocol.Encode(protocol.Hello{Room: room, Name: name, Players: 2, Token: token}))
	return p
}

func TestResumeTokensAre256BitHex(t *testing.T) {
	h := newHarness(t)
	a := h.join("tok", "a", 2, "", false, session.Options{})
	if len(a.s.Token()) != 64 || strings.Trim(a.s.Token(), "0123456789abcdef") != "" {
		t.Fatalf("token %q is not 64 hex chars", a.s.Token())
	}
}

func TestWrongTokenDoesNotTakeOverASlot(t *testing.T) {
	h := newHarness(t)
	a := h.join("tk", "a", 2, "", false, session.Options{})
	h.join("tk", "b", 2, "", false, session.Options{})
	tok := a.s.Token()
	guess := tok[:len(tok)-1] + "x"
	p := hello(h, "tk", "mallory", guess)
	w := decodeAll(t, p.take())[0].(protocol.Welcome)
	if w.Slot != protocol.Spectator {
		t.Fatalf("near-miss token got slot %d", w.Slot)
	}
}

// The slot that owns an input is the connection's, never anything the
// client says: a spectator's inputs are dropped and a player's inputs land
// under its own slot.
func TestInputsAreBoundToTheConnection(t *testing.T) {
	h := newHarness(t)
	a := h.join("bind", "a", 2, "", false, session.Options{})
	b := h.join("bind", "b", 2, "", false, session.Options{})
	spec := hello(h, "bind", "s", "")
	spec.take()
	cmd := sim.Command{Kind: sim.CmdStop, Units: []sim.EntityID{1}}.Encode()
	h.relay.HandleFrame(spec, protocol.Encode(protocol.Input{Tick: 0, Data: cmd}))
	h.relay.HandleFrame(b.p, protocol.Encode(protocol.Input{Tick: 0, Data: cmd}))
	a.p.take()
	h.relay.Tick()
	for _, m := range decodeAll(t, a.p.take()) {
		if bd, ok := m.(protocol.Bundle); ok {
			if len(bd.Inputs) != 1 || bd.Inputs[0].Player != 1 {
				t.Fatalf("bundle %+v", bd)
			}
		}
	}
}

func TestInputFloodIsCappedPerTick(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.MaxInputsPerTick = 4
	h := newHarnessWith(t, cfg)
	a := h.join("flood", "a", 2, "", false, session.Options{})
	h.join("flood", "b", 2, "", false, session.Options{})
	for i := 0; i < 50; i++ {
		h.relay.HandleFrame(a.p, protocol.Encode(protocol.Input{Tick: 0, Data: sim.Command{Kind: sim.CmdStop, Units: []sim.EntityID{1}}.Encode()}))
	}
	a.p.take()
	h.relay.Tick()
	h.relay.HandleFrame(a.p, protocol.Encode(protocol.Input{Tick: 1, Data: sim.Command{Kind: sim.CmdStop, Units: []sim.EntityID{1}}.Encode()}))
	h.relay.Tick()
	var sizes []int
	for _, m := range decodeAll(t, a.p.take()) {
		if bd, ok := m.(protocol.Bundle); ok {
			sizes = append(sizes, len(bd.Inputs))
		}
	}
	if len(sizes) != 2 || sizes[0] != 4 || sizes[1] != 1 {
		t.Fatalf("bundle sizes %v, want [4 1] (cap resets each tick)", sizes)
	}
}

func TestRoomAndSpectatorCaps(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.MaxRooms = 1
	cfg.MaxSpectators = 1
	h := newHarnessWith(t, cfg)
	hello(h, "one", "a", "")
	if e, ok := decodeAll(t, hello(h, "two", "b", "").take())[0].(protocol.Error); !ok || e.Text != "server full" {
		t.Fatal("second room should be refused")
	}
	hello(h, "one", "b", "")
	s1 := hello(h, "one", "s1", "")
	if _, ok := decodeAll(t, s1.take())[0].(protocol.Welcome); !ok {
		t.Fatal("first spectator refused")
	}
	if e, ok := decodeAll(t, hello(h, "one", "s2", "").take())[0].(protocol.Error); !ok || e.Text != "room full" {
		t.Fatal("second spectator should be refused")
	}
}

func TestMatchLengthIsBounded(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.MaxMatchTicks = 150
	h := newHarnessWith(t, cfg)
	a := h.join("len", "a", 2, "", false, session.Options{})
	h.join("len", "b", 2, "", false, session.Options{})
	h.steps(160)
	if a.s.Err() != "match length limit reached" {
		t.Fatalf("err %q", a.s.Err())
	}
	h.relay.WaitForSaves()
	if len(h.relay.Rooms()) != 0 || len(h.store.files) != 1 {
		t.Fatal("room should close and save its replay")
	}
}

func TestNamesAndRoomsAreSanitised(t *testing.T) {
	h := newHarness(t)
	if e, ok := decodeAll(t, hello(h, "bad\x00room", "a", "").take())[0].(protocol.Error); !ok || e.Text != "bad room name" {
		t.Fatal("control character in room name accepted")
	}
	a := h.join("names", "<b>\x1b[31mevil\u0085"+strings.Repeat("x", 100), 2, "", false, session.Options{})
	h.join("names", "b", 2, "", false, session.Options{})
	n := a.s.Names()[0]
	if strings.ContainsAny(n, "\x1b\u0085") || len([]rune(n)) > protocol.MaxNameLen {
		t.Fatalf("name not sanitised: %q", n)
	}
}

func TestRoomsListIsSortedAndDescribesRooms(t *testing.T) {
	h := newHarness(t)
	hello(h, "zeta", "z", "")
	hello(h, "alpha", "a1", "")
	hello(h, "alpha", "a2", "")
	hello(h, "alpha", "w", "") // full and started: spectator
	rooms := h.relay.Rooms()
	if len(rooms) != 2 || rooms[0].ID != "alpha" || rooms[1].ID != "zeta" {
		t.Fatalf("rooms %+v", rooms)
	}
	a := rooms[0]
	if !a.Started || a.Size != 2 || a.Connected != 2 || a.Spectators != 1 || len(a.Players) != 2 || a.Players[1] != "a2" {
		t.Fatalf("alpha %+v", a)
	}
}
