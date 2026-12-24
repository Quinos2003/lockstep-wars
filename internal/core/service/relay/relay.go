// Package relay is the server side of the lockstep protocol. It never runs
// the simulation. It groups players into rooms, closes one tick per Tick()
// call by broadcasting the ordered inputs for it, keeps the input log for
// reconnects, late joins and replays, and compares state hashes to detect
// desyncs.
package relay

import (
	"crypto/subtle"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/replay"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/ports"
)

// Config tunes the relay.
type Config struct {
	InputDelay uint8  // ticks between issuing and executing a command
	TickRate   uint8  // ticks per second the adapter calls Tick at
	MaxAhead   uint32 // inputs further ahead than this are dropped
	HashWindow uint32 // ticks of hash history kept per room
	IdleTicks  uint32 // a started room with nobody connected closes after this

	// Abuse limits. The relay trusts nothing a client sends beyond its
	// own commands, and bounds what one client can make it store.
	MaxInputsPerTick uint32 // per player, inputs accepted between two Tick calls
	MaxRooms         int
	MaxSpectators    int    // per room
	MaxMatchTicks    uint32 // bounds the input log; the match ends at this length

	// CheckpointEvery asks one player for a state snapshot this often
	// (ticks). Once its hash matches the hash every connected player
	// reported, it becomes the room checkpoint: reconnects and late joins
	// restore it and replay only the bundles after it. 0 disables.
	CheckpointEvery uint32

	// Adaptive input delay. Each player's lag is measured in ticks as the
	// gap between the relay closing a tick and receiving that player's
	// hash for it (one round trip plus a frame). Every DelayEvery ticks the
	// room delay becomes the worst smoothed lag plus one tick of margin,
	// clamped to [MinDelay, MaxDelay]; it rises at once and falls one tick
	// per update. Clients only use it to pick target ticks, so changing it
	// never affects determinism.
	AdaptiveDelay bool
	MinDelay      uint8
	MaxDelay      uint8
	DelayEvery    uint32
}

// maxLagSample ignores hashes this many ticks late or more: they come from
// a client fast-forwarding through a catch-up, not from network latency.
const maxLagSample = 30

// DefaultConfig is used by cmd/relay.
func DefaultConfig() Config {
	return Config{InputDelay: 3, TickRate: sim.TickRate, MaxAhead: 50, HashWindow: 200, IdleTicks: 300,
		MaxInputsPerTick: 16, MaxRooms: 256, MaxSpectators: 16, MaxMatchTicks: 2 * 60 * 60 * sim.TickRate,
		CheckpointEvery: 30 * sim.TickRate,
		AdaptiveDelay:   true, MinDelay: 2, MaxDelay: 10, DelayEvery: 2 * sim.TickRate}
}

// Service is the relay. It is safe for concurrent use.
type Service struct {
	mu      sync.Mutex
	cfg     Config
	store   ports.ReplayStore
	log     ports.Logger
	entropy ports.Entropy
	rooms   map[string]*room
	peers   map[ports.Peer]*member
}

// New builds a relay service.
func New(cfg Config, store ports.ReplayStore, log ports.Logger, entropy ports.Entropy) *Service {
	return &Service{cfg: cfg, store: store, log: log, entropy: entropy,
		rooms: map[string]*room{}, peers: map[ports.Peer]*member{}}
}

type member struct {
	room *room
	slot uint8 // protocol.Spectator for observers
}

type slotState struct {
	name      string
	token     string
	peer      ports.Peer
	connected bool
	nextSeq   uint32 // relay-assigned sequence, keeps per-player order stable
	inputs    uint32 // inputs received since the last Tick
	lagQ      int32  // smoothed lag in quarter ticks
	haveLag   bool
}

type room struct {
	id         string
	size       int
	started    bool
	seed       uint64
	slots      []*slotState
	spectators []ports.Peer
	nextTick   uint32
	pending    map[uint32][]protocol.BundleInput
	log        []protocol.Bundle
	hashes     map[uint32][]hashEntry
	desyncTick uint32
	desynced   bool
	reported   bool
	snapshots  map[uint8][]byte
	idle       uint32
	closed     bool

	agreedTick  uint32 // latest tick every connected player hashed identically
	haveAgreed  bool
	checkpoint  *protocol.Checkpoint
	cpWanted    uint32 // tick of the outstanding checkpoint request
	cpRequested bool

	delay uint8 // current input delay handed to clients
}

type hashEntry struct {
	slot uint8
	hash uint64
}

// RoomInfo is a read-only view used by adapters and tests.
type RoomInfo struct {
	ID         string   `json:"id"`
	Size       int      `json:"size"`
	Started    bool     `json:"started"`
	Tick       uint32   `json:"tick"`
	Connected  int      `json:"connected"`
	Players    []string `json:"players"`
	Spectators int      `json:"spectators"`
	Desynced   bool     `json:"desynced"`
	DesyncAt   uint32   `json:"desyncAt"`
}

// Rooms lists rooms, for status pages and tests.
func (s *Service) Rooms() []RoomInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []RoomInfo
	for _, r := range s.rooms {
		c := 0
		for _, sl := range r.slots {
			if sl.connected {
				c++
			}
		}
		out = append(out, RoomInfo{ID: r.id, Size: r.size, Started: r.started, Tick: r.nextTick,
			Connected: c, Players: r.names(), Spectators: len(r.spectators),
			Desynced: r.desynced, DesyncAt: r.desyncTick})
	}
	slices.SortFunc(out, func(a, b RoomInfo) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func send(p ports.Peer, m protocol.Message) {
	if p != nil {
		_ = p.Send(protocol.Encode(m))
	}
}

func (r *room) broadcast(m protocol.Message) {
	frame := protocol.Encode(m)
	for _, sl := range r.slots {
		if sl.connected {
			_ = sl.peer.Send(frame)
		}
	}
	for _, p := range r.spectators {
		_ = p.Send(frame)
	}
}

func (r *room) names() []string {
	out := make([]string, len(r.slots))
	for i, sl := range r.slots {
		out[i] = sl.name
	}
	return out
}

// HandleFrame processes one frame from a peer.
func (s *Service) HandleFrame(p ports.Peer, frame []byte) {
	m, err := protocol.Decode(frame)
	if err != nil {
		return // ignore garbage; a misbehaving peer only hurts itself
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch m := m.(type) {
	case protocol.Hello:
		s.hello(p, m)
	case protocol.Input:
		s.input(p, m)
	case protocol.Hash:
		s.hash(p, m)
	case protocol.Snapshot:
		s.snapshot(p, m)
	}
}

// Fixed client-facing error texts; internal details only go to the log.
const (
	errBadRoom     = "bad room name"
	errServerFull  = "server full"
	errRoomFull    = "room full"
	errMatchLength = "match length limit reached"
)

// tokenBytes is the resume token size: 256 bits from the entropy port,
// which must be backed by a cryptographic source in production.
const tokenBytes = 32

func (s *Service) newToken() string {
	var b [tokenBytes]byte
	for i := 0; i < tokenBytes; i += 8 {
		v := s.entropy.Uint64()
		for j := 0; j < 8; j++ {
			b[i+j] = byte(v >> (8 * j))
		}
	}
	const digits = "0123456789abcdef"
	out := make([]byte, 2*tokenBytes)
	for i, v := range b {
		out[2*i], out[2*i+1] = digits[v>>4], digits[v&15]
	}
	return string(out)
}

// tokenSlot finds the slot owning a resume token. Every slot is compared
// in constant time so timing does not reveal how much of a guess matched.
func tokenSlot(r *room, token string) int {
	found := -1
	for i, sl := range r.slots {
		if subtle.ConstantTimeCompare([]byte(sl.token), []byte(token)) == 1 && found < 0 {
			found = i
		}
	}
	return found
}

// cleanName keeps printable characters only, so names are safe to show.
func cleanName(n string) string {
	out := make([]rune, 0, len(n))
	for _, r := range n {
		if r >= 0x20 && r != 0x7f && !(r >= 0x80 && r < 0xa0) {
			out = append(out, r)
		}
		if len(out) == protocol.MaxNameLen {
			break
		}
	}
	return string(out)
}

func (s *Service) hello(p ports.Peer, h protocol.Hello) {
	if _, known := s.peers[p]; known {
		return
	}
	if h.Room == "" || len(h.Room) > protocol.MaxNameLen || cleanName(h.Room) != h.Room {
		send(p, protocol.Error{Text: errBadRoom})
		return
	}
	name := cleanName(h.Name)
	r := s.rooms[h.Room]
	if r == nil {
		if len(s.rooms) >= s.cfg.MaxRooms {
			send(p, protocol.Error{Text: errServerFull})
			return
		}
		size := int(h.Players)
		if size < 2 {
			size = 2
		}
		if size > sim.MaxPlayers {
			size = sim.MaxPlayers
		}
		r = &room{id: h.Room, size: size, delay: s.cfg.InputDelay, pending: map[uint32][]protocol.BundleInput{},
			hashes: map[uint32][]hashEntry{}, snapshots: map[uint8][]byte{}}
		s.rooms[h.Room] = r
	}

	// Reconnect into an existing slot.
	if h.Token != "" {
		if i := tokenSlot(r, h.Token); i >= 0 {
			sl := r.slots[i]
			if sl.connected && sl.peer != nil {
				delete(s.peers, sl.peer)
				sl.peer.Close()
			}
			sl.peer, sl.connected = p, true
			s.peers[p] = &member{room: r, slot: uint8(i)}
			s.welcome(p, r, uint8(i), sl.token)
			if r.started {
				s.catchUp(p, r)
			}
			s.log.Printf("room %s: slot %d reconnected at tick %d", r.id, i, r.nextTick)
			return
		}
	}

	// Spectate when asked, or when there is no free seat.
	if h.Spectate || r.started || len(r.slots) >= r.size {
		if len(r.spectators) >= s.cfg.MaxSpectators {
			send(p, protocol.Error{Text: errRoomFull})
			return
		}
		r.spectators = append(r.spectators, p)
		s.peers[p] = &member{room: r, slot: protocol.Spectator}
		s.welcome(p, r, protocol.Spectator, "")
		if r.started {
			s.catchUp(p, r)
		}
		s.log.Printf("room %s: spectator joined at tick %d", r.id, r.nextTick)
		return
	}

	if name == "" {
		name = "player " + strconv.Itoa(len(r.slots)+1)
	}
	sl := &slotState{name: name, token: s.newToken(), peer: p, connected: true}
	r.slots = append(r.slots, sl)
	slot := uint8(len(r.slots) - 1)
	s.peers[p] = &member{room: r, slot: slot}
	s.welcome(p, r, slot, sl.token)
	if len(r.slots) == r.size {
		r.started = true
		r.seed = s.entropy.Uint64()
		r.broadcast(protocol.Start{Seed: r.seed, Names: r.names()})
		s.log.Printf("room %s: started with %d players, seed %d", r.id, r.size, r.seed)
	}
}

func (s *Service) welcome(p ports.Peer, r *room, slot uint8, token string) {
	send(p, protocol.Welcome{Slot: slot, Token: token, InputDelay: r.delay,
		TickRate: s.cfg.TickRate, Players: uint8(r.size)})
}

// catchUp sends Start plus every bundle so far, so the client can rebuild
// the world by fast-forwarding.
func (s *Service) catchUp(p ports.Peer, r *room) {
	send(p, protocol.Start{Seed: r.seed, Names: r.names()})
	if cp := r.checkpoint; cp != nil {
		send(p, *cp)
		send(p, protocol.Catchup{Bundles: r.log[cp.Tick+1:]})
	} else {
		send(p, protocol.Catchup{Bundles: r.log})
	}
	if r.reported {
		send(p, protocol.DesyncReport{Tick: r.desyncTick, Lines: []string{"(desync reported before you joined)"}})
	}
}

func (s *Service) input(p ports.Peer, in protocol.Input) {
	m := s.peers[p]
	if m == nil || m.slot == protocol.Spectator || !m.room.started {
		return
	}
	r := m.room
	tick := in.Tick
	if tick < r.nextTick {
		tick = r.nextTick // late: the tick is closed, use the next open one
	}
	if tick > r.nextTick+s.cfg.MaxAhead {
		return
	}
	sl := r.slots[m.slot]
	if sl.inputs >= s.cfg.MaxInputsPerTick {
		return // flood: drop; the player loses those commands, nobody desyncs
	}
	sl.inputs++
	r.pending[tick] = append(r.pending[tick], protocol.BundleInput{Player: m.slot, Seq: sl.nextSeq, Data: in.Data})
	sl.nextSeq++
}

// Tick closes the next tick in every started room and broadcasts its
// bundle. The adapter calls it TickRate times per second.
func (s *Service) Tick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, r := range s.rooms {
		if !r.started {
			if !r.anyConnected() {
				delete(s.rooms, id)
			}
			continue
		}
		for _, sl := range r.slots {
			sl.inputs = 0
		}
		if r.nextTick >= s.cfg.MaxMatchTicks {
			r.broadcast(protocol.Error{Text: errMatchLength})
			s.closeRoom(r)
			delete(s.rooms, id)
			continue
		}
		b := protocol.Bundle{Tick: r.nextTick, Inputs: r.pending[r.nextTick]}
		delete(r.pending, r.nextTick)
		r.log = append(r.log, b)
		r.broadcast(b)
		r.nextTick++
		s.requestCheckpoint(r)
		s.adaptDelay(r)
		if old := r.nextTick - 1; old >= s.cfg.HashWindow {
			delete(r.hashes, old-s.cfg.HashWindow)
		}
		if r.anyConnected() {
			r.idle = 0
		} else if r.idle++; r.idle >= s.cfg.IdleTicks {
			s.closeRoom(r)
			delete(s.rooms, id)
		}
	}
}

func (r *room) anyConnected() bool {
	for _, sl := range r.slots {
		if sl.connected {
			return true
		}
	}
	return false
}

func (s *Service) hash(p ports.Peer, h protocol.Hash) {
	m := s.peers[p]
	if m == nil || m.slot == protocol.Spectator {
		return
	}
	r := m.room
	if !r.started || h.Tick >= r.nextTick || r.nextTick-h.Tick > s.cfg.HashWindow {
		return
	}
	entries := r.hashes[h.Tick]
	for _, e := range entries {
		if e.slot == m.slot {
			return
		}
	}
	r.slots[m.slot].sampleLag(int32(r.nextTick - h.Tick - 1))
	entries = append(entries, hashEntry{slot: m.slot, hash: h.Hash})
	r.hashes[h.Tick] = entries
	if entries[0].hash == h.Hash {
		if len(entries) >= r.connectedCount() && (!r.haveAgreed || h.Tick > r.agreedTick) && !r.desynced {
			r.agreedTick, r.haveAgreed = h.Tick, true
		}
		return
	}
	// mismatch: keep the earliest diverging tick
	if r.desynced && h.Tick >= r.desyncTick {
		return
	}
	if r.reported {
		return
	}
	r.desynced = true
	r.desyncTick = h.Tick
	r.snapshots = map[uint8][]byte{}
	s.log.Printf("room %s: DESYNC at tick %d (slot %d vs slot %d)", r.id, h.Tick, entries[0].slot, m.slot)
	r.broadcast(protocol.SnapshotRequest{Tick: h.Tick})
}

func (s *Service) snapshot(p ports.Peer, sn protocol.Snapshot) {
	m := s.peers[p]
	if m == nil || m.slot == protocol.Spectator {
		return
	}
	r := m.room
	if r.cpRequested && sn.Tick == r.cpWanted && !(r.desynced && sn.Tick == r.desyncTick) {
		s.acceptCheckpoint(r, sn)
		return
	}
	if !r.desynced || r.reported || sn.Tick != r.desyncTick {
		return
	}
	r.snapshots[m.slot] = sn.Data
	want := 0
	for _, sl := range r.slots {
		if sl.connected {
			want++
		}
	}
	if len(r.snapshots) < want || len(r.snapshots) < 2 {
		return
	}
	lines := s.diffSnapshots(r)
	r.reported = true
	rep := protocol.DesyncReport{Tick: r.desyncTick, Lines: lines}
	for _, l := range lines {
		s.log.Printf("room %s: desync tick %d: %s", r.id, r.desyncTick, l)
	}
	r.broadcast(rep)
}

func (sl *slotState) sampleLag(lag int32) {
	if lag < 0 || lag >= maxLagSample {
		return
	}
	if !sl.haveLag {
		sl.lagQ, sl.haveLag = lag*4, true
		return
	}
	sl.lagQ = (sl.lagQ*3 + lag*4) / 4
}

// adaptDelay recomputes the room's input delay from the players' lag.
func (s *Service) adaptDelay(r *room) {
	if !s.cfg.AdaptiveDelay || s.cfg.DelayEvery == 0 || r.nextTick%s.cfg.DelayEvery != 0 {
		return
	}
	worst, have := int32(0), false
	for _, sl := range r.slots {
		if sl.connected && sl.haveLag {
			have = true
			if sl.lagQ > worst {
				worst = sl.lagQ
			}
		}
	}
	if !have {
		return
	}
	want := (worst+3)/4 + 1
	if want < int32(s.cfg.MinDelay) {
		want = int32(s.cfg.MinDelay)
	}
	if want > int32(s.cfg.MaxDelay) {
		want = int32(s.cfg.MaxDelay)
	}
	cur := int32(r.delay)
	switch {
	case want > cur:
	case want < cur:
		want = cur - 1
	default:
		return
	}
	r.delay = uint8(want)
	s.log.Printf("room %s: input delay now %d ticks", r.id, want)
	r.broadcast(protocol.Delay{Ticks: r.delay})
}

func (r *room) connectedCount() int {
	n := 0
	for _, sl := range r.slots {
		if sl.connected {
			n++
		}
	}
	return n
}

// requestCheckpoint asks the lowest connected slot for its state at the
// latest agreed tick.
func (s *Service) requestCheckpoint(r *room) {
	if s.cfg.CheckpointEvery == 0 || r.desynced || !r.haveAgreed || r.nextTick%s.cfg.CheckpointEvery != 0 {
		return
	}
	if r.checkpoint != nil && r.agreedTick <= r.checkpoint.Tick {
		return
	}
	for _, sl := range r.slots {
		if sl.connected {
			r.cpWanted, r.cpRequested = r.agreedTick, true
			send(sl.peer, protocol.SnapshotRequest{Tick: r.agreedTick})
			return
		}
	}
}

// acceptCheckpoint stores a snapshot only if it hashes to the value every
// connected player agreed on, so one client cannot plant a bad state.
func (s *Service) acceptCheckpoint(r *room, sn protocol.Snapshot) {
	r.cpRequested = false
	entries := r.hashes[sn.Tick]
	if len(entries) == 0 || sim.HashBytes(sn.Data) != entries[0].hash {
		s.log.Printf("room %s: checkpoint for tick %d rejected (hash mismatch)", r.id, sn.Tick)
		return
	}
	r.checkpoint = &protocol.Checkpoint{Tick: sn.Tick, Data: sn.Data}
}

// diffSnapshots compares every reported snapshot against the lowest slot's.
func (s *Service) diffSnapshots(r *room) []string {
	var base sim.Snapshot
	baseSlot := -1
	var lines []string
	for slot := 0; slot < len(r.slots); slot++ {
		data, ok := r.snapshots[uint8(slot)]
		if !ok {
			continue
		}
		snap, err := sim.DecodeSnapshot(data)
		name := "p" + strconv.Itoa(slot)
		if err != nil {
			lines = append(lines, name+": undecodable snapshot")
			continue
		}
		if baseSlot < 0 {
			base, baseSlot = snap, slot
			continue
		}
		d := sim.Diff(base, snap, "p"+strconv.Itoa(baseSlot), name)
		if len(d) > 40 {
			d = append(d[:40], "... "+strconv.Itoa(len(d)-40)+" more differences")
		}
		lines = append(lines, d...)
	}
	if len(lines) == 0 {
		lines = []string{"snapshots identical; hash mismatch only"}
	}
	return lines
}

// Disconnect forgets a peer. A player's slot stays reserved for reconnect.
func (s *Service) Disconnect(p ports.Peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.peers[p]
	if m == nil {
		return
	}
	delete(s.peers, p)
	r := m.room
	if m.slot == protocol.Spectator {
		for i, sp := range r.spectators {
			if sp == p {
				r.spectators = append(r.spectators[:i], r.spectators[i+1:]...)
				break
			}
		}
		return
	}
	sl := r.slots[m.slot]
	if sl.peer == p {
		sl.connected = false
		sl.peer = nil
		s.log.Printf("room %s: slot %d disconnected at tick %d", r.id, m.slot, r.nextTick)
		if !r.started {
			// before start a seat can simply be freed
			r.slots = append(r.slots[:m.slot], r.slots[m.slot+1:]...)
			for _, mm := range s.peers {
				if mm.room == r && mm.slot != protocol.Spectator && mm.slot > m.slot {
					mm.slot--
				}
			}
		}
	}
}

// Replay returns the input log of a room so far.
func (s *Service) Replay(roomID string) (replay.Replay, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rooms[roomID]
	if r == nil || !r.started {
		return replay.Replay{}, false
	}
	return r.replay(s.cfg.TickRate), true
}

func (r *room) replay(rate uint8) replay.Replay {
	return replay.Replay{Seed: r.seed, TickRate: rate, Names: r.names(),
		Bundles: append([]protocol.Bundle(nil), r.log...)}
}

func (s *Service) closeRoom(r *room) {
	if r.closed {
		return
	}
	r.closed = true
	if !r.started || len(r.log) == 0 {
		return
	}
	name := r.id + "-" + strconv.FormatUint(r.seed, 36) + ".lswr"
	if err := s.store.Save(name, r.replay(s.cfg.TickRate).Encode()); err != nil {
		s.log.Printf("room %s: saving replay failed: %v", r.id, err)
		return
	}
	s.log.Printf("room %s: replay saved as %s (%d ticks)", r.id, name, len(r.log))
}

// Shutdown saves replays for every started room.
func (s *Service) Shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rooms {
		s.closeRoom(r)
	}
}
