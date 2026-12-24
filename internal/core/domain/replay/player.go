package replay

import "github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"

// KeyframeEvery is how often the player snapshots the world while playing,
// so seeking backwards restores a nearby state instead of replaying from
// tick 0.
const KeyframeEvery = 300

// Player steps through a replay and can seek in both directions.
type Player struct {
	r         Replay
	w         *sim.World
	keyframes []keyframe // ascending by tick
}

type keyframe struct {
	tick uint32 // world.Tick of the saved state
	data []byte
}

// NewPlayer starts a replay at tick 0.
func NewPlayer(r Replay) *Player {
	p := &Player{r: r}
	p.reset()
	return p
}

func (p *Player) reset() {
	p.w = sim.New(p.r.Seed, len(p.r.Names))
}

// World is the current world.
func (p *Player) World() *sim.World { return p.w }

// Replay returns the replay being played.
func (p *Player) Replay() Replay { return p.r }

// Len is the number of ticks in the replay.
func (p *Player) Len() int { return len(p.r.Bundles) }

// Tick is the next tick to execute (equals ticks played so far).
func (p *Player) Tick() int { return int(p.w.Tick) }

// Step plays up to n ticks and returns how many ran.
func (p *Player) Step(n int) int {
	ran := 0
	for ran < n && int(p.w.Tick) < len(p.r.Bundles) {
		p.w.Step(Inputs(p.r.Bundles[p.w.Tick]))
		ran++
		if p.w.Tick%KeyframeEvery == 0 {
			p.saveKeyframe()
		}
	}
	return ran
}

func (p *Player) saveKeyframe() {
	if n := len(p.keyframes); n > 0 && p.keyframes[n-1].tick >= p.w.Tick {
		return
	}
	p.keyframes = append(p.keyframes, keyframe{tick: p.w.Tick, data: p.w.EncodeState()})
}

// Seek moves to tick t (clamped to the replay), restoring the closest
// earlier keyframe when going backwards.
func (p *Player) Seek(t int) {
	if t < 0 {
		t = 0
	}
	if t > len(p.r.Bundles) {
		t = len(p.r.Bundles)
	}
	if t < int(p.w.Tick) {
		p.reset()
		for i := len(p.keyframes) - 1; i >= 0; i-- {
			if int(p.keyframes[i].tick) <= t {
				if w, err := sim.Restore(p.keyframes[i].data); err == nil {
					p.w = w
				}
				break
			}
		}
	}
	p.Step(t - int(p.w.Tick))
}
