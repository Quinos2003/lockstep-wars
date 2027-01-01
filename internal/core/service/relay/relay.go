// Package relay is the server side of the lockstep protocol. It never runs
// the simulation. It groups players into rooms, closes one tick per Tick()
// call by broadcasting the ordered inputs for it, keeps the input log for
// reconnects, late joins and replays, and compares state hashes to detect
// desyncs.
package relay

import (
	"crypto/subtle"
	"strconv"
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

	// SnapshotWait is how many ticks the relay waits for desync snapshots
	// before reporting with what it has. A client whose snapshot ring no
	// longer holds the tick never answers.
	SnapshotWait uint32
}

// DefaultConfig is used by cmd/relay.
func DefaultConfig() Config {
	return Config{InputDelay: 3, TickRate: sim.TickRate, MaxAhead: 50, HashWindow: 200, IdleTicks: 300,
		MaxInputsPerTick: 16, MaxRooms: 256, MaxSpectators: 16, MaxMatchTicks: 2 * 60 * 60 * sim.TickRate,
		SnapshotWait: 5 * sim.TickRate}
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
	saves   sync.WaitGroup // replay saves running outside the lock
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
	snapUntil  uint32 // tick at which the desync report goes out regardless
	idle       uint32
	closed     bool

	lateInputs    uint32 // inputs for a closed tick, moved to the next open one
	droppedInputs uint32 // inputs over a per-tick cap

	seal *sealer
}

// sealer replays a room's log through a private world, only as far as it
// has grown since the last call, to produce the replay checkpoints. The
// relay otherwise never runs the sim; this runs outside the service lock.
type sealer struct {
	mu    sync.Mutex
	seed  uint64
	names int
	w     *sim.World
	cps   []uint64
}

func (z *sealer) sealed(rep replay.Replay) replay.Replay {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.w == nil {
		z.w = sim.New(z.seed, z.names)
	}
	for int(z.w.Tick) < len(rep.Bundles) {
		z.w.Step(replay.Inputs(rep.Bundles[z.w.Tick]))
		if z.w.Tick%replay.CheckpointEvery == 0 {
			z.cps = append(z.cps, z.w.Hash())
		}
	}
	rep.Checkpoints = append([]uint64(nil), z.cps...)
	rep.Final = z.w.Hash()
	return rep
}

type hashEntry struct {
	slot uint8
	hash uint64
}

// RoomInfo is a read-only view used by adapters and tests.
type RoomInfo struct {
	ID            string
	Size          int
	Started       bool
	Tick          uint32
	Connected     int
	Desynced      bool
	DesyncAt      uint32
	LateInputs    uint32
	DroppedInputs uint32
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
			Connected: c, Desynced: r.desynced, DesyncAt: r.desyncTick,
			LateInputs: r.lateInputs, DroppedInputs: r.droppedInputs})
	}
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
		r = &room{id: h.Room, size: size, pending: map[uint32][]protocol.BundleInput{},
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
		r.seal = &sealer{seed: r.seed, names: r.size}
		r.broadcast(protocol.Start{Seed: r.seed, Names: r.names()})
		s.log.Printf("room %s: started with %d players, seed %d", r.id, r.size, r.seed)
	}
}

func (s *Service) welcome(p ports.Peer, r *room, slot uint8, token string) {
	send(p, protocol.Welcome{Slot: slot, Token: token, InputDelay: s.cfg.InputDelay,
		TickRate: s.cfg.TickRate, Players: uint8(r.size)})
}

// catchupChunkBytes bounds one Catchup frame, so a late joiner to a long
// match gets several frames instead of one too large to receive.
const catchupChunkBytes = 256 << 10

// catchUp sends Start plus every bundle so far, so the client can rebuild
// the world by fast-forwarding. Bundles go in order, split into Catchup
// frames of about catchupChunkBytes.
func (s *Service) catchUp(p ports.Peer, r *room) {
	send(p, protocol.Start{Seed: r.seed, Names: r.names()})
	for _, chunk := range catchupChunks(r.log, catchupChunkBytes) {
		send(p, protocol.Catchup{Bundles: chunk})
	}
	if r.reported {
		send(p, protocol.DesyncReport{Tick: r.desyncTick, Lines: []string{"(desync reported before you joined)"}})
	}
}

// catchupChunks splits a log into runs whose encoded size stays near max.
// A run always holds at least one bundle.
func catchupChunks(log []protocol.Bundle, max int) [][]protocol.Bundle {
	var out [][]protocol.Bundle
	start, size := 0, 0
	for i, b := range log {
		n := 6 // tick and input count
		for _, in := range b.Inputs {
			n += 9 + len(in.Data)
		}
		if i > start && size+n > max {
			out = append(out, log[start:i])
			start, size = i, 0
		}
		size += n
	}
	if start < len(log) || len(log) == 0 {
		out = append(out, log[start:])
	}
	return out
}

func (s *Service) input(p ports.Peer, in protocol.Input) {
	m := s.peers[p]
	if m == nil || m.slot == protocol.Spectator || !m.room.started {
		return
	}
	r := m.room
	tick := in.Tick
	if tick < r.nextTick {
		// The tick is closed. Sessions schedule past the newest bundle they
		// hold, so this means a slow link; keep the command, count it.
		tick = r.nextTick
		r.lateInputs++
	}
	if tick > r.nextTick+s.cfg.MaxAhead {
		return
	}
	sl := r.slots[m.slot]
	if sl.inputs >= s.cfg.MaxInputsPerTick {
		r.droppedInputs++
		return // flood: drop; the player loses those commands, nobody desyncs
	}
	// Clients reject a bundle holding more than the per-player cap, so the
	// relay must never build one: keep the first (lowest Seq), drop later.
	n := 0
	for _, bi := range r.pending[tick] {
		if bi.Player == m.slot {
			n++
		}
	}
	if n >= protocol.MaxInputsPerPlayerPerTick {
		r.droppedInputs++
		return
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
		if r.desynced && !r.reported && r.nextTick >= r.snapUntil {
			s.report(r) // some client never sent its snapshot
		}
		b := protocol.Bundle{Tick: r.nextTick, Inputs: r.pending[r.nextTick]}
		delete(r.pending, r.nextTick)
		r.log = append(r.log, b)
		r.broadcast(b)
		r.nextTick++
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
	entries = append(entries, hashEntry{slot: m.slot, hash: h.Hash})
	r.hashes[h.Tick] = entries
	if entries[0].hash == h.Hash {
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
	r.snapUntil = r.nextTick + s.cfg.SnapshotWait
	s.log.Printf("room %s: DESYNC at tick %d (slot %d vs slot %d)", r.id, h.Tick, entries[0].slot, m.slot)
	r.broadcast(protocol.SnapshotRequest{Tick: h.Tick})
}

func (s *Service) snapshot(p ports.Peer, sn protocol.Snapshot) {
	m := s.peers[p]
	if m == nil || m.slot == protocol.Spectator {
		return
	}
	r := m.room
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
	s.report(r)
}

// report sends the desync report, built from whatever snapshots arrived.
func (s *Service) report(r *room) {
	lines := fitLines(s.diffSnapshots(r))
	r.reported = true
	rep := protocol.DesyncReport{Tick: r.desyncTick, Lines: lines}
	for _, l := range lines {
		s.log.Printf("room %s: desync tick %d: %s", r.id, r.desyncTick, l)
	}
	r.broadcast(rep)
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
		switch len(r.snapshots) {
		case 0:
			lines = []string{"no snapshots received; hash mismatch only"}
		case 1:
			lines = []string{"only one snapshot received; hash mismatch only"}
		default:
			lines = []string{"snapshots identical; hash mismatch only"}
		}
	}
	return lines
}

// fitLines trims a report to what clients accept: at most MaxDesyncLines
// lines of at most MaxTextLen bytes each. A diff line can be long (a path
// field lists every tile), and one oversize line would make clients reject
// the whole report.
func fitLines(lines []string) []string {
	const mark = " ..."
	if len(lines) > protocol.MaxDesyncLines {
		more := len(lines) - (protocol.MaxDesyncLines - 1)
		lines = append(lines[:protocol.MaxDesyncLines-1:protocol.MaxDesyncLines-1],
			"... "+strconv.Itoa(more)+" more lines")
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if len(l) > protocol.MaxTextLen {
			l = l[:protocol.MaxTextLen-len(mark)] + mark
		}
		out[i] = l
	}
	return out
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

// Replay returns the input log of a room so far, sealed with checkpoint
// hashes. Sealing steps a private world only over ticks it has not seen,
// outside the service lock.
func (s *Service) Replay(roomID string) (replay.Replay, bool) {
	s.mu.Lock()
	r := s.rooms[roomID]
	if r == nil || !r.started {
		s.mu.Unlock()
		return replay.Replay{}, false
	}
	rep, z := r.replay(s.cfg.TickRate), r.seal
	s.mu.Unlock()
	return z.sealed(rep), true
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
	// Sealing a long match steps the sim over every tick not yet sealed, so
	// it runs off the lock and off the tick loop. Shutdown waits for it.
	name := r.id + "-" + strconv.FormatUint(r.seed, 36) + ".lswr"
	rep, z, id := r.replay(s.cfg.TickRate), r.seal, r.id
	s.saves.Add(1)
	go func() {
		defer s.saves.Done()
		if err := s.store.Save(name, z.sealed(rep).Encode()); err != nil {
			s.log.Printf("room %s: saving replay failed: %v", id, err)
			return
		}
		s.log.Printf("room %s: replay saved as %s (%d ticks)", id, name, len(rep.Bundles))
	}()
}

// WaitForSaves blocks until every replay save started so far has finished.
func (s *Service) WaitForSaves() { s.saves.Wait() }

// Shutdown saves replays for every started room and waits for every save
// to finish.
func (s *Service) Shutdown() {
	s.mu.Lock()
	for _, r := range s.rooms {
		s.closeRoom(r)
	}
	s.mu.Unlock()
	s.saves.Wait()
}
