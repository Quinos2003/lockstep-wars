// Package session is the client side of the lockstep protocol. It owns the
// local world, schedules local commands with input delay, executes ticks
// only when the relay's bundle for that tick is present, reports a hash
// after every tick and keeps recent snapshots for desync reports.
//
// It does no I/O: frames come in through HandleFrame and go out through
// TakeOutbox, so the same code runs in tests and inside WebAssembly.
package session

import (
	"errors"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/replay"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

// snapshotRing is how many recent tick snapshots are kept for desync
// reports. At 10 ticks/s this is 12.8 s of history.
const snapshotRing = 128

// State is where the session is in its lifecycle.
type State uint8

const (
	StateConnecting State = iota
	StateLobby            // welcomed, waiting for the room to fill
	StatePlaying
	StateFailed
)

// Options tune a session.
type Options struct {
	// InjectDesyncAt corrupts one entity right after this tick runs, to
	// demo and test desync detection. Zero disables it.
	InjectDesyncAt uint32
}

// Session is one client's lockstep state machine.
type Session struct {
	opts Options

	state      State
	slot       uint8
	token      string
	delay      uint32
	tickRate   uint8
	roomSize   uint8
	names      []string
	seed       uint64
	world      *sim.World
	nextSeq    uint32
	bundles    map[uint32]protocol.Bundle
	snapshots  [snapshotRing]snapshot
	outbox     [][]byte
	report     *protocol.DesyncReport
	errText    string
	latestTick uint32 // highest bundle tick received
	haveBundle bool
}

type snapshot struct {
	tick  uint32
	valid bool
	data  []byte
}

// New creates a session.
func New(opts Options) *Session {
	return &Session{opts: opts, bundles: map[uint32]protocol.Bundle{}, slot: protocol.Spectator}
}

// Join queues the Hello frame. Pass the token from a previous Welcome to
// reconnect into the same slot.
func (s *Session) Join(room, name string, players uint8, token string, spectate bool) {
	s.send(protocol.Hello{Room: room, Name: name, Players: players, Token: token, Spectate: spectate})
}

func (s *Session) send(m protocol.Message) { s.outbox = append(s.outbox, protocol.Encode(m)) }

// TakeOutbox returns and clears the frames waiting to be sent.
func (s *Session) TakeOutbox() [][]byte {
	out := s.outbox
	s.outbox = nil
	return out
}

// ErrUnexpected is returned for frames a client should never receive.
var ErrUnexpected = errors.New("session: unexpected message")

// HandleFrame processes one frame from the relay.
func (s *Session) HandleFrame(frame []byte) error {
	m, err := protocol.Decode(frame)
	if err != nil {
		return err
	}
	switch m := m.(type) {
	case protocol.Welcome:
		s.slot = m.Slot
		s.token = m.Token
		s.delay = uint32(m.InputDelay)
		s.tickRate = m.TickRate
		s.roomSize = m.Players
		if s.state == StateConnecting {
			s.state = StateLobby
		}
	case protocol.Start:
		s.seed = m.Seed
		s.names = m.Names
		s.world = sim.New(m.Seed, len(m.Names))
		s.bundles = map[uint32]protocol.Bundle{}
		s.snapshots = [snapshotRing]snapshot{}
		s.haveBundle = false
		s.state = StatePlaying
	case protocol.Delay:
		s.delay = uint32(m.Ticks)
	case protocol.Checkpoint:
		s.restore(m)
	case protocol.Bundle:
		s.addBundle(m)
	case protocol.Catchup:
		for _, b := range m.Bundles {
			s.addBundle(b)
		}
	case protocol.SnapshotRequest:
		if snap, ok := s.snapshotAt(m.Tick); ok {
			s.send(protocol.Snapshot{Tick: m.Tick, Data: snap})
		}
	case protocol.DesyncReport:
		r := m
		s.report = &r
	case protocol.Error:
		s.errText = m.Text
		s.state = StateFailed
	default:
		return ErrUnexpected
	}
	return nil
}

// restore jumps the world to a relay checkpoint (state after tick
// cp.Tick), so only later bundles need replaying.
func (s *Session) restore(cp protocol.Checkpoint) {
	if s.world == nil || cp.Tick < s.world.Tick {
		return
	}
	w, err := sim.Restore(cp.Data)
	if err != nil || w.Tick != cp.Tick+1 || w.Seed != s.seed {
		return // fall back to replaying from tick 0
	}
	s.world = w
	for t := range s.bundles {
		if t < w.Tick {
			delete(s.bundles, t)
		}
	}
	s.snapshots[cp.Tick%snapshotRing] = snapshot{tick: cp.Tick, valid: true, data: cp.Data}
}

func (s *Session) addBundle(b protocol.Bundle) {
	if s.world == nil || b.Tick < s.world.Tick {
		return // already executed
	}
	s.bundles[b.Tick] = b
	if !s.haveBundle || b.Tick > s.latestTick {
		s.latestTick = b.Tick
		s.haveBundle = true
	}
}

// Issue schedules a local command for the tick input-delay ticks ahead of
// the next tick to execute. Spectators cannot issue commands.
func (s *Session) Issue(c sim.Command) {
	if s.world == nil || s.slot == protocol.Spectator || s.state != StatePlaying {
		return
	}
	s.send(protocol.Input{Tick: s.world.Tick + s.delay, Seq: s.nextSeq, Data: c.Encode()})
	s.nextSeq++
}

// Advance executes up to max ticks for which bundles are present and
// returns how many ran. Hashes for executed ticks are queued for the relay.
func (s *Session) Advance(max int) int {
	if s.world == nil {
		return 0
	}
	ran := 0
	for ran < max {
		b, ok := s.bundles[s.world.Tick]
		if !ok {
			break
		}
		delete(s.bundles, s.world.Tick)
		tick := s.world.Tick
		s.world.Step(replay.Inputs(b))
		if s.opts.InjectDesyncAt != 0 && tick == s.opts.InjectDesyncAt && len(s.world.Entities) > 0 {
			s.world.Entities[0].HP-- // deliberate divergence for the demo
		}
		state := s.world.EncodeState()
		s.snapshots[tick%snapshotRing] = snapshot{tick: tick, valid: true, data: state}
		if s.slot != protocol.Spectator {
			s.send(protocol.Hash{Tick: tick, Hash: sim.HashBytes(state)})
		}
		ran++
	}
	return ran
}

func (s *Session) snapshotAt(tick uint32) ([]byte, bool) {
	sn := s.snapshots[tick%snapshotRing]
	if !sn.valid || sn.tick != tick {
		return nil, false
	}
	return sn.data, true
}

// World is the local simulation, or nil before Start.
func (s *Session) World() *sim.World { return s.world }

// State returns the lifecycle state.
func (s *Session) State() State { return s.state }

// Slot is the player slot, or protocol.Spectator.
func (s *Session) Slot() uint8 { return s.slot }

// Token is the resume token for reconnecting.
func (s *Session) Token() string { return s.token }

// Names are the player names in slot order.
func (s *Session) Names() []string { return s.names }

// RoomSize is the number of player slots.
func (s *Session) RoomSize() uint8 { return s.roomSize }

// Pending is how many ticks are buffered and ready to run.
func (s *Session) Pending() int {
	if s.world == nil || !s.haveBundle || s.latestTick < s.world.Tick {
		return 0
	}
	return int(s.latestTick - s.world.Tick + 1)
}

// Delay is the current input delay in ticks.
func (s *Session) Delay() int { return int(s.delay) }

// Desync returns the relay's desync report, if any.
func (s *Session) Desync() *protocol.DesyncReport { return s.report }

// Err returns the relay's fatal error text, if any.
func (s *Session) Err() string { return s.errText }
