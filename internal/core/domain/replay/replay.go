// Package replay stores a match as its input log: seed, players and every
// bundle in order. Playing the log through the sim reproduces the match.
package replay

import (
	"errors"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/codec"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

const (
	magic   = "LSWR"
	version = 1
)

// Replay is a recorded match.
type Replay struct {
	Seed     uint64
	TickRate uint8
	Names    []string
	Bundles  []protocol.Bundle
}

// ErrBadReplay is returned for undecodable replay bytes.
var ErrBadReplay = errors.New("replay: bad file")

// Encode serialises a replay.
func (r Replay) Encode() []byte {
	var w codec.W
	w.B = append(w.B, magic...)
	w.U8(version)
	w.U64(r.Seed)
	w.U8(r.TickRate)
	w.U8(uint8(len(r.Names)))
	for _, n := range r.Names {
		w.Str(n)
	}
	w.U32(uint32(len(r.Bundles)))
	for _, b := range r.Bundles {
		protocol.EncodeBundle(&w, b)
	}
	return w.B
}

// Decode parses replay bytes.
func Decode(b []byte) (Replay, error) {
	if len(b) < len(magic) || string(b[:len(magic)]) != magic {
		return Replay{}, ErrBadReplay
	}
	rd := codec.R{B: b[len(magic):]}
	if rd.U8() != version {
		return Replay{}, ErrBadReplay
	}
	var r Replay
	r.Seed = rd.U64()
	r.TickRate = rd.U8()
	n := int(rd.U8())
	if n < 1 || n > sim.MaxPlayers {
		return Replay{}, ErrBadReplay
	}
	for i := 0; i < n; i++ {
		r.Names = append(r.Names, rd.Str())
	}
	nb := rd.U32()
	for i := uint32(0); i < nb && rd.Err == nil; i++ {
		bd := protocol.DecodeBundle(&rd)
		if bd.Tick != i {
			return Replay{}, ErrBadReplay
		}
		r.Bundles = append(r.Bundles, bd)
	}
	if err := rd.Done(); err != nil {
		return Replay{}, ErrBadReplay
	}
	return r, nil
}

// Inputs converts a bundle into sim inputs.
func Inputs(b protocol.Bundle) []sim.Input {
	out := make([]sim.Input, len(b.Inputs))
	for i, in := range b.Inputs {
		out[i] = sim.Input{Player: sim.PlayerID(in.Player), Seq: in.Seq, Data: in.Data}
	}
	return out
}

// Play runs the replay through a fresh world. onTick, if set, is called
// after every tick. It returns the final world.
func (r Replay) Play(onTick func(w *sim.World)) *sim.World {
	w := sim.New(r.Seed, len(r.Names))
	for _, b := range r.Bundles {
		w.Step(Inputs(b))
		if onTick != nil {
			onTick(w)
		}
	}
	return w
}

// FirstDivergence returns the first index where two per-tick hash logs
// differ, or -1 if they agree over their common length.
func FirstDivergence(a, b []uint64) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return -1
}
