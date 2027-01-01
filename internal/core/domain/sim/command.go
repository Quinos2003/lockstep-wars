package sim

import (
	"errors"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/codec"
)

// CmdKind is a player command type.
type CmdKind uint8

const (
	CmdNone CmdKind = iota
	CmdMove
	CmdAttack
	CmdGather
	CmdBuild
	CmdTrain
	CmdStop
	cmdCount
)

// MaxCmdUnits caps how many units one command can address.
const MaxCmdUnits = 64

// Command is one player instruction. Which fields matter depends on Kind:
//
//	Move:   Units, X, Y
//	Attack: Units, Target
//	Gather: Units, Target (ore)
//	Build:  Units[0] (drone), Build, X, Y (top-left tile)
//	Train:  Units[0] (building), Build (kind to train)
//	Stop:   Units
type Command struct {
	Kind   CmdKind
	Units  []EntityID
	Target EntityID
	X, Y   int32
	Build  Kind
}

// Encode serialises a command. This byte form is what crosses the network;
// the relay treats it as opaque.
func (c Command) Encode() []byte {
	var w codec.W
	w.U8(uint8(c.Kind))
	w.U16(uint16(len(c.Units)))
	for _, u := range c.Units {
		w.U32(uint32(u))
	}
	w.U32(uint32(c.Target))
	w.I32(c.X)
	w.I32(c.Y)
	w.U8(uint8(c.Build))
	return w.B
}

// ErrBadCommand is returned for malformed command bytes.
var ErrBadCommand = errors.New("sim: bad command")

// DecodeCommand parses command bytes. Anything malformed is rejected, and
// the sim ignores rejected commands, so a hostile client cannot crash peers.
func DecodeCommand(b []byte) (Command, error) {
	r := codec.R{B: b}
	var c Command
	c.Kind = CmdKind(r.U8())
	n := int(r.U16())
	if n > MaxCmdUnits {
		return Command{}, ErrBadCommand
	}
	for i := 0; i < n && r.Err == nil; i++ {
		c.Units = append(c.Units, EntityID(r.U32()))
	}
	c.Target = EntityID(r.U32())
	c.X = r.I32()
	c.Y = r.I32()
	c.Build = Kind(r.U8())
	if err := r.Done(); err != nil {
		return Command{}, ErrBadCommand
	}
	if c.Kind == CmdNone || c.Kind >= cmdCount || len(c.Units) == 0 || !validBuild(c.Kind, c.Build) {
		return Command{}, ErrBadCommand
	}
	return c, nil
}

// validBuild limits the Build field per command so a hostile command is
// dropped before the world sees it: Build places a foundry, Train names a
// unit kind, and every other command leaves it at KindNone.
func validBuild(k CmdKind, b Kind) bool {
	switch k {
	case CmdBuild:
		return b == KindFoundry
	case CmdTrain:
		return b == KindDrone || b == KindWarden || b == KindSpark
	default:
		return b == KindNone
	}
}

// Input is one command from one player, as ordered by the relay.
type Input struct {
	Player PlayerID
	Seq    uint32
	Data   []byte
}

// sortInputs orders inputs by (player, seq). Insertion sort keeps it
// allocation free and stable; bundles are small.
func sortInputs(in []Input) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0; j-- {
			a, b := in[j-1], in[j]
			if a.Player < b.Player || (a.Player == b.Player && a.Seq <= b.Seq) {
				break
			}
			in[j-1], in[j] = b, a
		}
	}
}
