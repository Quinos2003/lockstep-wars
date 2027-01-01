package relay

import (
	"strings"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/replay"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

func TestFitLines(t *testing.T) {
	lines := make([]string, 300)
	for i := range lines {
		lines[i] = "x"
	}
	lines[0] = "entity 9 (drone) path: a=" + strings.Repeat("1,", 3000)
	got := fitLines(lines)
	if len(got) != protocol.MaxDesyncLines || got[len(got)-1] != "... 45 more lines" {
		t.Fatalf("%d lines, last %q", len(got), got[len(got)-1])
	}
	if len(got[0]) != protocol.MaxTextLen || !strings.HasSuffix(got[0], " ...") {
		t.Fatalf("long line is %d bytes", len(got[0]))
	}
	if _, err := protocol.Decode(protocol.Encode(protocol.DesyncReport{Lines: got})); err != nil {
		t.Fatalf("fitted report rejected: %v", err)
	}
	short := []string{"a", "b"}
	if g := fitLines(short); len(g) != 2 || g[0] != "a" || g[1] != "b" {
		t.Fatalf("short report changed: %q", g)
	}
	over := make([]string, protocol.MaxDesyncLines+1)
	if g := fitLines(over); len(g) != protocol.MaxDesyncLines || g[len(g)-1] != "... 2 more lines" {
		t.Fatalf("one line over the cap: %d lines, last %q", len(g), g[len(g)-1])
	}
	if g := fitLines([]string{strings.Repeat("y", protocol.MaxTextLen+1)}); len(g[0]) != protocol.MaxTextLen {
		t.Fatalf("one byte over the line cap left %d bytes", len(g[0]))
	}
	if g := fitLines([]string{strings.Repeat("y", protocol.MaxTextLen)}); len(g[0]) != protocol.MaxTextLen || strings.HasSuffix(g[0], " ...") {
		t.Fatal("a line exactly at the cap was changed")
	}
	exact := make([]string, protocol.MaxDesyncLines)
	if len(fitLines(exact)) != protocol.MaxDesyncLines || fitLines(exact)[protocol.MaxDesyncLines-1] != "" {
		t.Fatal("a report exactly at the cap was changed")
	}
}

func TestCatchupChunks(t *testing.T) {
	log := make([]protocol.Bundle, 20000)
	for i := range log {
		log[i].Tick = uint32(i)
		if i%3 == 0 {
			log[i].Inputs = []protocol.BundleInput{{Player: 1, Data: make([]byte, 100)}}
		}
	}
	const max = 64 << 10
	chunks := catchupChunks(log, max)
	if len(chunks) < 2 {
		t.Fatalf("%d chunks for a %d-bundle log", len(chunks), len(log))
	}
	next := uint32(0)
	for i, c := range chunks {
		frame := protocol.Encode(protocol.Catchup{Bundles: c})
		if len(frame) > max+16 {
			t.Fatalf("chunk %d frame is %d bytes", i, len(frame))
		}
		if _, err := protocol.Decode(frame); err != nil {
			t.Fatalf("chunk %d rejected: %v", i, err)
		}
		for _, b := range c {
			if b.Tick != next {
				t.Fatalf("chunk %d: tick %d, want %d", i, b.Tick, next)
			}
			next++
		}
	}
	if next != uint32(len(log)) {
		t.Fatalf("chunks hold %d bundles of %d", next, len(log))
	}
	if c := catchupChunks(nil, max); len(c) != 1 || len(c[0]) != 0 {
		t.Fatal("empty log should still send one empty catchup")
	}
	big := []protocol.Bundle{{Inputs: []protocol.BundleInput{{Data: make([]byte, 1000)}}}, {Tick: 1}}
	if c := catchupChunks(big, 10); len(c) != 2 || len(c[0]) != 1 {
		t.Fatal("a bundle over the chunk size must still go, alone")
	}
}

func TestCleanName(t *testing.T) {
	cases := map[string]string{
		"ana":                   "ana",
		"an\u202ea":             "ana", // right-to-left override
		"a\u200bn\u200da":       "ana", // zero-width space and joiner
		"  a   b\t\tc  ":        "a b c",
		"\x1b[31mred":           "[31mred",
		strings.Repeat("x", 40): strings.Repeat("x", protocol.MaxNameLen),
		"\u540d\u524d\ufeff":    "\u540d\u524d", // trailing BOM
	}
	for in, want := range cases {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

type nopLog struct{}

func (nopLog) Printf(string, ...any) {}

// A sim panic in the sealer costs the replay, never the process.
func TestSealerRecoversFromSimPanic(t *testing.T) {
	z := &sealer{seed: 1, names: 2}
	z.w = &sim.World{Players: make([]sim.Player, 2)} // no grid: Step panics
	z.feed(protocol.Bundle{Tick: 0})
	if _, ok := z.sealed(replay.Replay{Bundles: []protocol.Bundle{{Tick: 0}}}, nopLog{}); ok {
		t.Fatal("sealed a replay after a sim panic")
	}
	if !z.broken {
		t.Fatal("sealer not marked broken")
	}
}

// The relay lets the sealer catch up every sealEvery ticks while the match
// runs, so closing a long match only seals the last stretch.
func TestSealerKeepsUpDuringMatch(t *testing.T) {
	s := New(DefaultConfig(), nopStore{}, nopLog{}, &seqEntropy{})
	for _, name := range []string{"a", "b"} {
		s.HandleFrame(&nopPeer{}, protocol.Encode(protocol.Hello{Room: "bg", Name: name, Players: 2}))
	}
	for i := 0; i < 2*sealEvery+5; i++ {
		s.Tick()
	}
	s.WaitForSaves()
	z := s.rooms["bg"].seal
	z.wmu.Lock()
	tick := z.w.Tick
	z.wmu.Unlock()
	if tick < 2*sealEvery {
		t.Fatalf("sealer at tick %d after %d ticks", tick, 2*sealEvery+5)
	}
}

type nopStore struct{}

func (nopStore) Save(string, []byte) error { return nil }

// nopPeer has a field so two of them are distinct map keys (pointers to
// zero-size values may compare equal).
type nopPeer struct{ _ byte }

func (*nopPeer) Send([]byte) error { return nil }
func (*nopPeer) Close()            {}

type seqEntropy struct{ n uint64 }

func (e *seqEntropy) Uint64() uint64 { e.n++; return e.n }

// When the sealer has stepped past the log snapshot being sealed (a tick
// can close between copying the log and sealing it), the result must still
// match sealing that snapshot from scratch.
func TestSealerSealsAPrefix(t *testing.T) {
	z := &sealer{seed: 3, names: 2}
	var log []protocol.Bundle
	for i := 0; i < 250; i++ {
		b := protocol.Bundle{Tick: uint32(i)}
		log = append(log, b)
		z.feed(b)
	}
	z.background(nopLog{})
	for _, n := range []int{250, 180, 100, 0} {
		rep := replay.Replay{Seed: 3, TickRate: sim.TickRate, Names: []string{"a", "b"}, Bundles: log[:n]}
		got, ok := z.sealed(rep, nopLog{})
		want := rep
		want.Seal()
		if !ok || got.Final != want.Final || len(got.Checkpoints) != len(want.Checkpoints) {
			t.Fatalf("prefix %d: final %#x want %#x, %d checkpoints want %d",
				n, got.Final, want.Final, len(got.Checkpoints), len(want.Checkpoints))
		}
		for i := range want.Checkpoints {
			if got.Checkpoints[i] != want.Checkpoints[i] {
				t.Fatalf("prefix %d: checkpoint %d differs", n, i)
			}
		}
	}
}

type lineLog struct{ lines []string }

func (l *lineLog) Printf(format string, args ...any) { l.lines = append(l.lines, format) }

// A state too big for one Checkpoint frame is not kept: the previous
// checkpoint stays and the overflow is logged once.
func TestSealerSkipsOversizeCheckpoint(t *testing.T) {
	z := &sealer{seed: 1, names: 2, cpEvery: 10}
	feed := func(n int) {
		for i := 0; i < n; i++ {
			z.queue = append(z.queue, protocol.Bundle{Tick: uint32(z.fed)})
			z.fed++
		}
	}
	lg := &lineLog{}
	feed(10)
	z.advance(lg)
	if cp := z.checkpoint(); cp == nil || cp.Tick != 9 {
		t.Fatalf("first checkpoint %+v", cp)
	}
	z.cpMax = len(z.checkpoint().Data) - 1
	feed(30)
	z.advance(lg)
	if cp := z.checkpoint(); cp.Tick != 9 {
		t.Fatalf("oversize state replaced the checkpoint (now tick %d)", cp.Tick)
	}
	if len(lg.lines) != 1 {
		t.Fatalf("logged %d times, want once", len(lg.lines))
	}
}

// Lag is an exponential average in quarter ticks (weight 1/4 on the new
// sample), so one spike moves it a quarter of the way.
func TestLagSmoothing(t *testing.T) {
	var sl slotState
	for _, lag := range []int32{2, 2, 2} {
		sl.sampleLag(lag)
	}
	if sl.lagQ != 8 {
		t.Fatalf("steady lag 2: %d quarter ticks, want 8", sl.lagQ)
	}
	sl.sampleLag(20)
	if sl.lagQ != (8*3+80)/4 {
		t.Fatalf("after a spike of 20: %d quarter ticks, want %d", sl.lagQ, (8*3+80)/4)
	}
	sl.sampleLag(-1)
	sl.sampleLag(maxLagSample)
	if sl.lagQ != (8*3+80)/4 {
		t.Fatal("out-of-range samples were counted")
	}
}
