// Package sim is the deterministic game simulation. Given the same seed,
// player count and ordered inputs it produces the same state, bit for bit,
// on every machine. Rules: fixed-point only, entities kept in a slice sorted
// by ID, no map iteration, no goroutines, no clock, all randomness from the
// world's own RNG.
package sim

import "github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"

// RulesVersion identifies the sim's behaviour. Bump it whenever a change
// makes the same inputs play out differently: replays record it and refuse
// to play under other rules.
const RulesVersion uint16 = 1

// TickRate is the number of sim ticks per second.
const TickRate = 10

// MaxPlayers is the largest supported room.
const MaxPlayers = 6

// Neutral owns ore nodes.
const Neutral PlayerID = 255

// EntityID identifies an entity. IDs are never reused.
type EntityID uint32

// PlayerID is a player slot, 0..MaxPlayers-1.
type PlayerID uint8

// Kind is an entity type.
type Kind uint8

const (
	KindNone Kind = iota
	KindHub
	KindFoundry
	KindOre
	KindDrone
	KindWarden
	KindSpark
	kindCount
)

var kindNames = [kindCount]string{"none", "hub", "foundry", "ore", "drone", "warden", "spark"}

func (k Kind) String() string {
	if k < kindCount {
		return kindNames[k]
	}
	return "unknown"
}

// OrderKind is what a unit is currently doing.
type OrderKind uint8

const (
	OrderIdle OrderKind = iota
	OrderMove
	OrderAttack
	OrderGather
	OrderBuild     // walking to a site to place a building
	OrderConstruct // standing next to a site, adding progress
)

var orderNames = []string{"idle", "move", "attack", "gather", "build", "construct"}

func (o OrderKind) String() string {
	if int(o) < len(orderNames) {
		return orderNames[o]
	}
	return "unknown"
}

// Gather phases.
const (
	GatherToNode uint8 = iota
	GatherMining
	GatherReturning
)

// Tile is a grid coordinate.
type Tile struct{ X, Y int32 }

// Stats are the static numbers for a kind.
type Stats struct {
	Building   bool
	Size       int32 // footprint in tiles (buildings and ore)
	HP         int32
	Speed      fixed.F // tiles per tick
	Sight      int32   // tiles
	Cost       int32   // ore
	TrainTicks int32   // ticks to train (units) or build (buildings)
	Damage     int32
	Range      fixed.F // tiles, measured centre to centre minus target radius
	Cooldown   int32   // ticks between attacks
	// Trains lists what the kind can produce, padded with KindNone. It is
	// an array so a copy from StatsOf cannot alias the shared table.
	Trains [maxTrains]Kind
}

// maxTrains is the most kinds one building can produce.
const maxTrains = 2

// CanTrain reports whether the kind can produce k. KindNone never matches,
// so the padding in Trains is never trainable.
func (s Stats) CanTrain(k Kind) bool {
	if k == KindNone {
		return false
	}
	for _, t := range s.Trains {
		if t == k {
			return true
		}
	}
	return false
}

// stats is indexed by Kind. Treat as read-only.
var stats = [kindCount]Stats{
	KindHub: {Building: true, Size: 3, HP: 1500, Sight: 9, Trains: [maxTrains]Kind{KindDrone}},
	KindFoundry: {Building: true, Size: 2, HP: 800, Sight: 7, Cost: 150, TrainTicks: 120,
		Trains: [maxTrains]Kind{KindWarden, KindSpark}},
	KindOre:    {Building: true, Size: 1, HP: 1},
	KindDrone:  {HP: 40, Speed: fixed.FromRatio(1, 4), Sight: 6, Cost: 50, TrainTicks: 60, Damage: 4, Range: fixed.FromRatio(3, 4), Cooldown: 10},
	KindWarden: {HP: 160, Speed: fixed.FromRatio(1, 5), Sight: 7, Cost: 100, TrainTicks: 90, Damage: 14, Range: fixed.FromRatio(3, 4), Cooldown: 10},
	KindSpark:  {HP: 70, Speed: fixed.FromRatio(9, 40), Sight: 8, Cost: 120, TrainTicks: 100, Damage: 9, Range: fixed.FromInt(5), Cooldown: 12},
}

// StatsOf returns the stats for a kind.
func StatsOf(k Kind) Stats {
	if k < kindCount {
		return stats[k]
	}
	return Stats{}
}

// Gameplay constants.
const (
	StartOre      = 200
	OrePerNode    = 1500
	CarryAmount   = 8
	MineTicks     = 20
	MaxQueue      = 5
	RepathTicks   = 10
	OreSearchDist = 12
	// MaxUnits caps one player's units, counting those queued. It bounds
	// per-tick cost and keeps a full six-player state snapshot well under
	// the protocol's snapshot limit.
	MaxUnits = 250
)

// Entity is everything the sim knows about one object. All fields are
// part of the canonical state encoding and therefore of the hash.
type Entity struct {
	ID    EntityID
	Owner PlayerID
	Kind  Kind
	Pos   fixed.Vec // centre, in tile units
	HP    int32

	// Buildings and ore: top-left tile of the footprint.
	Origin Tile

	// Unit orders.
	Order     OrderKind
	Target    EntityID
	Goal      Tile
	BuildKind Kind
	Phase     uint8
	Path      []int32 // tile indices still to walk
	Pathed    bool    // a path has been computed for the current goal
	Flow      bool    // moving as part of a group, following a flow field
	Spread    int32   // group arrival radius in tiles
	Repath    int32   // ticks until the path is recomputed
	Cooldown  int32
	Carry     int32
	Work      int32
	Auto      bool // order was chosen by the unit, not the player

	// Buildings.
	Progress      int32 // construction progress; complete when >= TrainTicks
	Queue         []Kind
	QueueProgress int32

	// Ore.
	Amount int32

	// dmg is damage taken this tick, applied after every entity has acted
	// so that the ID order never decides who strikes first. It is always
	// zero between ticks, so it never reaches the state encoding.
	dmg int32
}

// Complete reports whether a building has finished construction.
func (e *Entity) Complete() bool {
	s := StatsOf(e.Kind)
	return !s.Building || e.Kind == KindOre || e.Kind == KindHub || e.Progress >= s.TrainTicks
}

// Radius is the entity's collision/targeting radius.
func (e *Entity) Radius() fixed.F {
	s := StatsOf(e.Kind)
	if s.Building {
		return fixed.FromInt(int(s.Size)).DivInt(2)
	}
	return fixed.FromRatio(3, 10)
}

// IsUnit reports whether the entity is a mobile unit.
func (e *Entity) IsUnit() bool { return !StatsOf(e.Kind).Building }

// Player is per-slot economy state.
type Player struct {
	Ore   int32
	Alive bool
}
