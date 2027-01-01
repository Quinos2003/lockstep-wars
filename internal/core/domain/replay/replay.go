// Package replay stores a match as its input log: seed, players and every
// bundle in order. Playing the log through the sim reproduces the match.
//
// A replay also records the sim rules version and the state hash every
// CheckpointEvery ticks plus at the end, so a file recorded under other
// rules is refused and a file that no longer plays the same game says where
// it diverged instead of quietly showing a different match.
package replay

import (
	"errors"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/codec"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

const (
	magic   = "LSWR"
	version = 2
)

// CheckpointEvery is the tick spacing of recorded state hashes.
const CheckpointEvery = 100

// Replay is a recorded match.
type Replay struct {
	Seed     uint64
	TickRate uint8
	Names    []string
	Bundles  []protocol.Bundle
	// Checkpoints[i] is the state hash after (i+1)*CheckpointEvery ticks,
	// and Final the hash after the last bundle. Seal fills both.
	Checkpoints []uint64
	Final       uint64
}

var (
	// ErrBadReplay is returned for undecodable replay bytes.
	ErrBadReplay = errors.New("replay: bad file")
	// ErrRulesVersion is returned for a replay recorded under other rules.
	ErrRulesVersion = errors.New("replay: recorded with a different sim rules version")
	// ErrDiverged is returned by Verify when playback misses a checkpoint.
	ErrDiverged = errors.New("replay: playback diverged from the recording")
)

// Encode serialises a replay.
func (r Replay) Encode() []byte {
	var w codec.W
	w.B = append(w.B, magic...)
	w.U8(version)
	w.U16(sim.RulesVersion)
	w.U64(r.Seed)
	w.U8(r.TickRate)
	if len(r.Names) > 0xff {
		panic("replay: name count does not fit the file format")
	}
	w.U8(uint8(len(r.Names)))
	for _, n := range r.Names {
		w.Str(n)
	}
	w.U32(uint32(len(r.Bundles)))
	for _, b := range r.Bundles {
		protocol.EncodeBundle(&w, b)
	}
	w.U32(uint32(len(r.Checkpoints)))
	for _, h := range r.Checkpoints {
		w.U64(h)
	}
	w.U64(r.Final)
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
	if v := rd.U16(); rd.Err == nil && v != sim.RulesVersion {
		return Replay{}, ErrRulesVersion
	}
	var r Replay
	r.Seed = rd.U64()
	r.TickRate = rd.U8()
	if r.TickRate != sim.TickRate {
		return Replay{}, ErrBadReplay
	}
	n := int(rd.U8())
	if n < 1 || n > sim.MaxPlayers {
		return Replay{}, ErrBadReplay
	}
	for i := 0; i < n; i++ {
		r.Names = append(r.Names, rd.Str())
	}
	nb := rd.U32()
	if nb > protocol.MaxMatchTicks {
		return Replay{}, ErrBadReplay // each bundle costs a tick to verify
	}
	for i := uint32(0); i < nb && rd.Err == nil; i++ {
		bd := protocol.DecodeBundle(&rd)
		if bd.Tick != i {
			return Replay{}, ErrBadReplay
		}
		r.Bundles = append(r.Bundles, bd)
	}
	nc := rd.U32()
	if rd.Err == nil && nc != uint32(len(r.Bundles)/CheckpointEvery) {
		return Replay{}, ErrBadReplay
	}
	for i := uint32(0); i < nc && rd.Err == nil; i++ {
		r.Checkpoints = append(r.Checkpoints, rd.U64())
	}
	r.Final = rd.U64()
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

// hashes plays the replay and returns its checkpoints and final hash.
func (r Replay) hashes() ([]uint64, uint64) {
	var cps []uint64
	n := 0
	w := r.Play(func(w *sim.World) {
		n++
		if n%CheckpointEvery == 0 {
			cps = append(cps, w.Hash())
		}
	})
	return cps, w.Hash()
}

// Seal plays the replay and records its checkpoints and final hash. Call
// it once the bundle log is complete, before Encode.
func (r *Replay) Seal() { r.Checkpoints, r.Final = r.hashes() }

// Verify plays the replay and compares it with the recorded hashes. It
// returns the tick of the first missed checkpoint (the final tick for the
// final hash) with ErrDiverged, or -1 and nil when playback matches.
func (r Replay) Verify() (int, error) {
	cps, final := r.hashes()
	if i := FirstDivergence(cps, r.Checkpoints); i >= 0 || len(cps) != len(r.Checkpoints) {
		if i < 0 {
			i = min(len(cps), len(r.Checkpoints))
		}
		return (i + 1) * CheckpointEvery, ErrDiverged
	}
	if final != r.Final {
		return len(r.Bundles), ErrDiverged
	}
	return -1, nil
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
