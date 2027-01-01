package relay

import (
	"strings"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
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
