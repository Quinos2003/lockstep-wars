// Package simbot is a scripted opponent that produces realistic command
// streams (gather, train, build, attack) for tests and headless runs. It
// reads the world it is given, so it must only be used to generate inputs;
// tests then feed the recorded inputs to independent worlds.
package simbot

import (
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

// Inputs returns the commands every player issues at the start of a tick.
func Inputs(w *sim.World) []sim.Input {
	var out []sim.Input
	for p := range w.Players {
		if !w.Players[p].Alive {
			continue
		}
		pid := sim.PlayerID(p)
		var seq uint32
		emit := func(c sim.Command) {
			// DecodeCommand rejects more than MaxCmdUnits units, so a big
			// army is split into several commands instead of being dropped.
			units := c.Units
			for len(units) > sim.MaxCmdUnits {
				c.Units = units[:sim.MaxCmdUnits]
				out = append(out, sim.Input{Player: pid, Seq: seq, Data: c.Encode()})
				seq++
				units = units[sim.MaxCmdUnits:]
			}
			c.Units = units
			out = append(out, sim.Input{Player: pid, Seq: seq, Data: c.Encode()})
			seq++
		}
		// stagger players so they do not all act on the same tick
		if (w.Tick+uint32(p)*3)%10 != 0 {
			continue
		}
		var hub, foundry *sim.Entity
		var idleDrones, fighters []sim.EntityID
		var drones int
		for _, e := range w.Entities {
			if e.Owner != pid {
				continue
			}
			switch e.Kind {
			case sim.KindHub:
				if hub == nil {
					hub = e
				}
			case sim.KindFoundry:
				if foundry == nil && e.Complete() {
					foundry = e
				}
			case sim.KindDrone:
				drones++
				if e.Order == sim.OrderIdle {
					idleDrones = append(idleDrones, e.ID)
				}
			case sim.KindWarden, sim.KindSpark:
				fighters = append(fighters, e.ID)
			}
		}
		if hub == nil {
			continue
		}
		ore := w.Players[p].Ore
		if len(idleDrones) > 0 {
			if node := nearestOre(w, hub); node != nil {
				emit(sim.Command{Kind: sim.CmdGather, Units: idleDrones, Target: node.ID})
			}
		}
		if foundry == nil && w.Tick >= 150 && ore >= 150 && len(idleDrones)+drones > 0 {
			if builder := firstDrone(w, pid); builder != 0 {
				site := sim.Tile{X: hub.Origin.X + 4, Y: hub.Origin.Y}
				if hub.Origin.X > sim.MapSize/2 {
					site.X = hub.Origin.X - 3
				}
				emit(sim.Command{Kind: sim.CmdBuild, Units: []sim.EntityID{builder}, Build: sim.KindFoundry, X: site.X, Y: site.Y})
			}
		}
		if drones < 8 && ore >= 50 && len(hub.Queue) == 0 {
			emit(sim.Command{Kind: sim.CmdTrain, Units: []sim.EntityID{hub.ID}, Build: sim.KindDrone})
		}
		if foundry != nil && len(foundry.Queue) < 2 && ore >= 120 {
			k := sim.KindWarden
			if w.Tick%20 == 0 {
				k = sim.KindSpark
			}
			emit(sim.Command{Kind: sim.CmdTrain, Units: []sim.EntityID{foundry.ID}, Build: k})
		}
		// gather fresh fighters at a rally point as a group (flow-field move)
		if len(fighters) >= 2 && len(fighters) < 4 && (w.Tick/10)%7 == 0 {
			rally := sim.Tile{X: hub.Origin.X + 6, Y: hub.Origin.Y + 6}
			if hub.Origin.X > sim.MapSize/2 {
				rally.X = hub.Origin.X - 5
			}
			if hub.Origin.Y > sim.MapSize/2 {
				rally.Y = hub.Origin.Y - 5
			}
			emit(sim.Command{Kind: sim.CmdMove, Units: fighters, X: rally.X, Y: rally.Y})
		}
		if len(fighters) >= 4 && (w.Tick/10)%5 == 0 {
			if target := enemyHub(w, pid); target != nil {
				emit(sim.Command{Kind: sim.CmdAttack, Units: fighters, Target: target.ID})
			}
		}
	}
	return out
}

func firstDrone(w *sim.World, p sim.PlayerID) sim.EntityID {
	for _, e := range w.Entities {
		if e.Owner == p && e.Kind == sim.KindDrone {
			return e.ID
		}
	}
	return 0
}

func nearestOre(w *sim.World, hub *sim.Entity) *sim.Entity {
	var best *sim.Entity
	var bestD fixed.F = -1
	for _, e := range w.Entities {
		if e.Kind != sim.KindOre || e.HP <= 0 {
			continue
		}
		d := fixed.DistSq(e.Pos, hub.Pos)
		if bestD < 0 || d < bestD {
			best, bestD = e, d
		}
	}
	return best
}

func enemyHub(w *sim.World, p sim.PlayerID) *sim.Entity {
	for _, e := range w.Entities {
		if e.Kind == sim.KindHub && e.Owner != p && e.Owner != sim.Neutral {
			return e
		}
	}
	return nil
}

// Record runs a reference world for ticks and returns the inputs used at
// every tick, ready to be replayed into fresh worlds.
func Record(seed uint64, players, ticks int) [][]sim.Input {
	w := sim.New(seed, players)
	log := make([][]sim.Input, ticks)
	for t := 0; t < ticks; t++ {
		in := Inputs(w)
		log[t] = clone(in)
		w.Step(in)
	}
	return log
}

func clone(in []sim.Input) []sim.Input {
	out := make([]sim.Input, len(in))
	copy(out, in)
	return out
}
