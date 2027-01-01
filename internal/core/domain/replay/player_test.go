package replay

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
)

func TestPlayerSeekMatchesStraightPlayback(t *testing.T) {
	r, hashes := record(9, 2, 1000)
	p := NewPlayer(r)
	at := func(tick int) {
		t.Helper()
		p.Seek(tick)
		if p.Tick() != tick {
			t.Fatalf("seek to %d landed on %d", tick, p.Tick())
		}
		if tick > 0 && p.World().Hash() != hashes[tick-1] {
			t.Fatalf("state after seeking to %d differs from playback", tick)
		}
	}
	at(950) // forward, saving keyframes
	at(10)  // back before the first keyframe
	at(640) // forward again
	at(305) // back to just after a keyframe
	at(950)
	at(280) // just before a keyframe
	at(1000)
	p.Seek(5000) // clamped
	if p.Tick() != 1000 || p.Len() != 1000 {
		t.Fatal("clamp failed")
	}
	if len(p.keyframes) != 1000/KeyframeEvery {
		t.Fatalf("%d keyframes", len(p.keyframes))
	}
}

func TestPlayerStepStopsAtEnd(t *testing.T) {
	r, _ := record(2, 2, 50)
	p := NewPlayer(r)
	if p.Step(80) != 50 || p.Step(1) != 0 {
		t.Fatal("stepped past the end")
	}
	if len(p.Replay().Names) != 2 || p.World().Tick != 50 {
		t.Fatal("wrong replay state")
	}
}

// SeekToward spreads a long seek over calls: each simulates at most max
// ticks and reports what is left; the end state matches straight playback.
func TestSeekTowardIsBounded(t *testing.T) {
	r, hashes := record(9, 2, 1000)
	p := NewPlayer(r)
	var left []int
	for {
		n := p.SeekToward(950, 300)
		left = append(left, n)
		if n == 0 {
			break
		}
	}
	if len(left) != 4 || left[0] != 650 || left[1] != 350 || left[2] != 50 {
		t.Fatalf("remaining per call %v, want [650 350 50 0]", left)
	}
	if p.World().Hash() != hashes[949] {
		t.Fatal("chunked seek state differs from playback")
	}
	if n := p.SeekToward(10, 300); n != 0 || p.Tick() != 10 || p.World().Hash() != hashes[9] {
		t.Fatalf("backward seek: %d left, tick %d", n, p.Tick())
	}
	if n := p.SeekToward(-4, 300); n != 0 || p.Tick() != 0 {
		t.Fatalf("negative seek: %d left, tick %d", n, p.Tick())
	}
}

// Long replays space keyframes so there are at most MaxKeyframes.
func TestLongReplaySpacesKeyframes(t *testing.T) {
	for _, c := range []struct{ ticks, every int }{
		{1000, KeyframeEvery},
		{KeyframeEvery * MaxKeyframes, KeyframeEvery},
		{KeyframeEvery*MaxKeyframes + 1, 2 * KeyframeEvery},
		{108000, 900},
	} {
		r := Replay{Seed: 1, Names: []string{"a", "b"}, Bundles: make([]protocol.Bundle, c.ticks)}
		p := NewPlayer(r)
		if int(p.every) != c.every || c.ticks/int(p.every) > MaxKeyframes {
			t.Errorf("%d ticks: keyframe every %d, want %d", c.ticks, p.every, c.every)
		}
	}
}

// The same tick must look the same however it was reached: a backwards
// seek restores the explored history saved with the keyframe.
func TestSeekBackKeepsExploredFog(t *testing.T) {
	r, _ := record(9, 2, 1000)
	straight := NewPlayer(r)
	straight.Step(640)
	sought := NewPlayer(r)
	sought.Step(950)
	sought.Seek(640)
	for p := range straight.World().Fog.Vis {
		a, b := straight.World().Fog.Vis[p], sought.World().Fog.Vis[p]
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("player %d tile %d: fog %d straight, %d after seeking back", p, i, a[i], b[i])
			}
		}
	}
}
