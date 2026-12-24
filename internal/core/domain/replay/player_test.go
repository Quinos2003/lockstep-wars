package replay

import "testing"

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
