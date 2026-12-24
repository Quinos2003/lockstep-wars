// Package session is the client side of the lockstep protocol. It owns the
// local world, schedules local commands with input delay, executes ticks
// only when the relay's bundle for that tick is present, reports a hash
// after every tick and keeps recent snapshots for desync reports.
//
// It does no I/O: frames come in through HandleFrame and go out through
// TakeOutbox, so the same code runs in tests and inside WebAssembly.
//
// The relay must send Welcome, then Start, then any Catchup and Bundles.
// Bundles or a Catchup before Start are rejected with ErrUnexpected.
//
// The relay sends every bundle exactly once, in order, over a reliable
// transport, and the session has no way to ask for one again. A missing
// tick (or a bundle dropped as too far ahead) stalls Advance until the
// client reconnects, when a fresh session receives Start and a full
// Catchup.
package session

import (
	"errors"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/replay"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

// snapshotRing is how many recent tick snapshots are kept for desync
// reports: 3.2 s at 10 ticks/s. The relay requests a snapshot as soon as
// hashes disagree, so a short ring is enough, and it bounds memory at the
// population cap (about 677 KB a state). A request for a tick that has left
// the ring gets no reply; the relay must not wait for one forever.
const snapshotRing = 32

// bundleWindow is how far past the next missing tick a bundle may be. It
// bounds what a buggy or hostile relay can make the client hold.
const bundleWindow = 2000

// maxOutbox caps frames waiting for the host to call TakeOutbox. Past it
// the oldest Hash frame is dropped first (the relay tolerates missing
// hashes), then the oldest frame of any kind.
const maxOutbox = 4096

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
	// DebugCorruptAtTick corrupts one entity right after this tick runs, to
	// demo and test desync detection. Zero, the default, disables it.
	DebugCorruptAtTick uint32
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
	contig     uint32 // next tick with no bundle yet, from world.Tick on
	lastHash   uint64 // hash after the last executed tick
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

func (s *Session) send(m protocol.Message) {
	if len(s.outbox) >= maxOutbox {
		drop := 0
		for i, f := range s.outbox {
			if len(f) > 0 && protocol.Type(f[0]) == protocol.TypeHash {
				drop = i
				break
			}
		}
		s.outbox = append(s.outbox[:drop], s.outbox[drop+1:]...)
	}
	s.outbox = append(s.outbox, protocol.Encode(m))
}

// TakeOutbox returns and clears the frames waiting to be sent.
func (s *Session) TakeOutbox() [][]byte {
	out := s.outbox
	s.outbox = nil
	return out
}

var (
	// ErrUnexpected is returned for frames a client should never receive,
	// or that arrive out of order.
	ErrUnexpected = errors.New("session: unexpected message")
	// ErrBadStart is returned for a Start with no players, or one that
	// leaves this client's player slot without a player.
	ErrBadStart = errors.New("session: bad start")
	// ErrNotPlaying is returned by Issue outside a match or for spectators.
	ErrNotPlaying = errors.New("session: not playing")
	// ErrBadCommand is returned by Issue for a command the sim would drop.
	ErrBadCommand = errors.New("session: invalid command")
	// ErrBadCheckpoint is returned for a checkpoint this client cannot
	// restore (another match, a tick mismatch, or a state format from a
	// different build). The relay sends only the bundles after it, so the
	// session cannot catch up and fails with a reload message instead.
	ErrBadCheckpoint = errors.New("session: cannot restore checkpoint")
)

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
		if len(m.Names) == 0 || (s.slot != protocol.Spectator && int(s.slot) >= len(m.Names)) {
			return ErrBadStart
		}
		s.seed = m.Seed
		s.names = m.Names
		s.world = sim.New(m.Seed, len(m.Names))
		s.bundles = map[uint32]protocol.Bundle{}
		for i := range s.snapshots {
			s.snapshots[i].valid = false // keep the buffers for reuse
		}
		s.haveBundle = false
		s.contig = 0
		s.lastHash = 0
		s.state = StatePlaying
	case protocol.Delay:
		s.delay = uint32(m.Ticks)
	case protocol.Checkpoint:
		if s.world == nil {
			return ErrUnexpected
		}
		if err := s.restore(m); err != nil {
			s.errText = "cannot restore the match state (client out of date?); reload the page"
			s.state = StateFailed
			return err
		}
	case protocol.Bundle:
		if s.world == nil {
			return ErrUnexpected
		}
		s.addBundle(m)
	case protocol.Catchup:
		if s.world == nil {
			return ErrUnexpected
		}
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
func (s *Session) restore(cp protocol.Checkpoint) error {
	if cp.Tick < s.world.Tick {
		return nil // already past it; the bundles after it still apply
	}
	w, err := sim.Restore(cp.Data)
	if err != nil || w.Tick != cp.Tick+1 || w.Seed != s.seed {
		return ErrBadCheckpoint
	}
	s.world = w
	for t := range s.bundles {
		if t < w.Tick {
			delete(s.bundles, t)
		}
	}
	// The next missing tick restarts from the restored tick, over whatever
	// bundles are already held.
	s.contig = w.Tick
	for {
		if _, ok := s.bundles[s.contig]; !ok {
			break
		}
		s.contig++
	}
	s.lastHash = sim.HashBytes(cp.Data)
	s.snapshots[cp.Tick%snapshotRing] = snapshot{tick: cp.Tick, valid: true, data: cp.Data}
	return nil
}

func (s *Session) addBundle(b protocol.Bundle) {
	if b.Tick < s.world.Tick {
		return // already executed
	}
	if b.Tick >= protocol.MaxMatchTicks || b.Tick >= s.contig+bundleWindow {
		return // too far ahead to be a real bundle; do not hold it
	}
	s.bundles[b.Tick] = b
	for {
		if _, ok := s.bundles[s.contig]; !ok {
			break
		}
		s.contig++
	}
	if !s.haveBundle || b.Tick > s.latestTick {
		s.latestTick = b.Tick
		s.haveBundle = true
	}
}

// Issue schedules a local command input-delay ticks past the relay's
// frontier: the next tick to run, or one past the newest bundle received if
// that is later. A client that has fallen behind (background tab, slow
// device, reconnect) therefore still sends for a tick the relay has not
// closed. It returns ErrNotPlaying outside a match or for spectators, and
// ErrBadCommand for a command the sim would drop, so the caller knows it
// did not happen.
func (s *Session) Issue(c sim.Command) error {
	if s.world == nil || s.slot == protocol.Spectator || s.state != StatePlaying {
		return ErrNotPlaying
	}
	data := c.Encode()
	if _, err := sim.DecodeCommand(data); err != nil {
		return ErrBadCommand
	}
	s.send(protocol.Input{Tick: s.frontier() + s.delay, Seq: s.nextSeq, Data: data})
	s.nextSeq++
	return nil
}

func (s *Session) frontier() uint32 {
	next := s.world.Tick
	if s.haveBundle && s.latestTick+1 > next {
		next = s.latestTick + 1
	}
	return next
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
		if s.opts.DebugCorruptAtTick != 0 && tick == s.opts.DebugCorruptAtTick && len(s.world.Entities) > 0 {
			s.world.Entities[0].HP-- // deliberate divergence for the demo
		}
		slot := &s.snapshots[tick%snapshotRing]
		slot.data = s.world.AppendState(slot.data[:0]) // reuse the slot's buffer
		slot.tick, slot.valid = tick, true
		state := slot.data
		s.lastHash = sim.HashBytes(state)
		if s.slot != protocol.Spectator {
			s.send(protocol.Hash{Tick: tick, Hash: s.lastHash})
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

// LastHash is the state hash after the last executed tick, computed once
// per tick by Advance; zero before the first tick.
func (s *Session) LastHash() uint64 { return s.lastHash }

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

// Pending is how many ticks are buffered and ready to run: those up to the
// first missing bundle.
func (s *Session) Pending() int {
	if s.world == nil || s.contig <= s.world.Tick {
		return 0
	}
	return int(s.contig - s.world.Tick)
}

// Delay is the current input delay in ticks.
func (s *Session) Delay() int { return int(s.delay) }

// Desync returns the relay's desync report, if any.
func (s *Session) Desync() *protocol.DesyncReport { return s.report }

// Err returns the relay's fatal error text, if any.
func (s *Session) Err() string { return s.errText }
