// Package relay is the server side of the lockstep protocol. It groups
// players into rooms, closes one tick per Tick() call by broadcasting the
// ordered inputs for it, keeps the input log for reconnects, late joins and
// replays, and compares state hashes to detect desyncs.
//
// The relay does not run the game for anyone. It runs the sim in two narrow
// places only: DecodeCommand to refuse commands no client would accept, and
// a background sealer per room that replays the log to compute the replay
// file's checkpoint hashes. The sealer runs off the service lock and
// recovers from panics, so a sim bug costs one replay, not the process.
//
// Limits it leaves to the transport adapter: per-IP connection counts (an
// unstarted room lives while one peer stays connected, so idle connections
// could fill MaxRooms) and a send queue sized in bytes to hold at least one
// full Catchup.
package relay

import (
	"crypto/subtle"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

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
	// MaxLogBytes bounds the input log's size. Each player may fill only
	// MaxLogBytes/size of it; past that their inputs are dropped, so one
	// player cannot end the match for everyone. The room-wide total is the
	// backstop: past it the match ends.
	MaxLogBytes int

	// SnapshotWait is how many ticks the relay waits for desync snapshots
	// before reporting with what it has. A client whose snapshot ring no
	// longer holds the tick never answers.
	SnapshotWait uint32

	// LobbyTicks is how long a room may wait to fill. An unstarted room
	// past it is closed with "room expired", so lobbies that never fill
	// cannot hold MaxRooms forever.
	LobbyTicks uint32

	// CheckpointEvery is how often (ticks) the relay keeps a checkpoint:
	// the world state its own replay sealer reached by stepping the input
	// log. Reconnects and late joins restore it and replay only the bundles
	// after it. It is built by the relay, never taken from a client, so no
	// player can plant a state. 0 disables.
	CheckpointEvery uint32

	// Adaptive input delay. Each player's lag is measured in ticks as the
	// gap between the relay closing a tick and receiving that player's
	// hash for it (one round trip plus a frame). Every DelayEvery ticks the
	// room delay becomes the worst smoothed lag plus one tick of margin,
	// clamped to [MinDelay, MaxDelay]; it moves at most one tick per
	// update. With 3+ players the single worst lag is ignored. Clients only use it to pick target ticks, so changing it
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
		MaxLogBytes: 16 << 20, SnapshotWait: 5 * sim.TickRate, LobbyTicks: 5 * 60 * sim.TickRate,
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
	saves   sync.WaitGroup // replay saves and background sealing, outside the lock

	expiredLobbies uint32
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
	lagFrom   uint32 // hashes for earlier ticks come from a catch-up, not latency
	logBytes  int    // this player's share of the input log so far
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
	lobby      uint32 // ticks spent waiting to fill
	idle       uint32
	closed     bool

	lateInputs       uint32 // inputs for a closed tick, moved to the next open one
	droppedInputs    uint32 // inputs over a cap, or commands the sim would drop
	snapshotRequests uint32 // hash mismatches that asked clients for snapshots
	logBytes         int    // encoded size of the input log so far
	playedTicks      int    // ticks closed while a player was connected

	seal  *sealer
	delay uint8 // current input delay handed to clients
}

// sealEvery is how often, in ticks, the relay lets the sealer catch up in
// the background, so closing a long match costs only the last stretch.
const sealEvery = 100

// sealer replays a room's log through a private world to compute the
// replay checkpoints. Tick feeds it each closed bundle under the service
// lock (an append); advance steps the world over what it was fed, off the
// lock, in the background every sealEvery ticks and once more at close.
type sealer struct {
	qmu   sync.Mutex
	queue []protocol.Bundle // fed but not yet stepped
	fed   int               // bundles fed so far

	wmu     sync.Mutex
	seed    uint64
	names   int
	w       *sim.World
	cps     []uint64
	broken  bool   // the sim panicked; no replay and no more checkpoints
	cpEvery uint32 // keep the world state every this many ticks (0 = never)
	cpMax   int    // largest state kept; 0 means protocol.MaxSnapshotBytes
	cpBig   bool   // an oversize state was already logged

	cpMu sync.Mutex
	cp   *protocol.Checkpoint // latest state kept for reconnects
}

// keepCheckpoint stores the current state for reconnects. A state too big
// for one Checkpoint frame would make every reconnecting client's decode
// fail, so it keeps the previous checkpoint instead and logs once.
func (z *sealer) keepCheckpoint(log ports.Logger) {
	data := z.w.EncodeState()
	max := z.cpMax
	if max == 0 {
		max = protocol.MaxSnapshotBytes
	}
	if len(data) > max {
		if !z.cpBig {
			z.cpBig = true
			log.Printf("replay sealer: state at tick %d is %d bytes, over the %d checkpoint limit; keeping the previous checkpoint", z.w.Tick-1, len(data), max)
		}
		return
	}
	cp := &protocol.Checkpoint{Tick: z.w.Tick - 1, Data: data}
	z.cpMu.Lock()
	z.cp = cp
	z.cpMu.Unlock()
}

// checkpoint returns the latest kept state, or nil.
func (z *sealer) checkpoint() *protocol.Checkpoint {
	z.cpMu.Lock()
	defer z.cpMu.Unlock()
	return z.cp
}

func (z *sealer) feed(b protocol.Bundle) {
	z.qmu.Lock()
	z.queue = append(z.queue, b)
	z.fed++
	z.qmu.Unlock()
}

// advance steps the world over every fed bundle. The caller holds wmu. A
// panic in the sim marks the sealer broken instead of killing the relay.
func (z *sealer) advance(log ports.Logger) {
	defer func() {
		if p := recover(); p != nil {
			z.broken = true
			log.Printf("replay sealer: sim panicked, replay will not be saved: %v", p)
		}
	}()
	if z.broken {
		return
	}
	if z.w == nil {
		z.w = sim.New(z.seed, z.names)
	}
	for {
		z.qmu.Lock()
		if len(z.queue) == 0 {
			z.queue = nil
			z.qmu.Unlock()
			return
		}
		b := z.queue[0]
		z.queue = z.queue[1:]
		z.qmu.Unlock()
		z.w.Step(replay.Inputs(b))
		if z.w.Tick%replay.CheckpointEvery == 0 {
			z.cps = append(z.cps, z.w.Hash()) // hash only where it is kept
		}
		if z.cpEvery > 0 && z.w.Tick%z.cpEvery == 0 {
			z.keepCheckpoint(log)
		}
	}
}

// background advances the sealer unless an advance is already running.
func (z *sealer) background(log ports.Logger) {
	if !z.wmu.TryLock() {
		return
	}
	defer z.wmu.Unlock()
	z.advance(log)
}

// sealed returns rep with the checkpoints and final hash for its bundles,
// or false if the sim panicked. rep must be a prefix of what was fed.
func (z *sealer) sealed(rep replay.Replay, log ports.Logger) (replay.Replay, bool) {
	z.wmu.Lock()
	defer z.wmu.Unlock()
	z.advance(log)
	n := len(rep.Bundles)
	if z.broken || n > int(z.w.Tick) {
		return replay.Replay{}, false
	}
	if int(z.w.Tick) != n {
		// A tick closed between copying the log and sealing it, so the
		// world is past this snapshot. Rare; seal it from scratch.
		return sealFresh(rep, log)
	}
	rep.Checkpoints = append([]uint64(nil), z.cps[:n/replay.CheckpointEvery]...)
	rep.Final = z.w.Hash()
	return rep, true
}

func sealFresh(rep replay.Replay, log ports.Logger) (out replay.Replay, ok bool) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("replay sealer: sim panicked, replay will not be saved: %v", p)
			out, ok = replay.Replay{}, false
		}
	}()
	rep.Seal()
	return rep, true
}

type hashEntry struct {
	slot uint8
	hash uint64
}

// RoomInfo is a read-only view used by adapters and tests.
type RoomInfo struct {
	ID               string   `json:"id"`
	Size             int      `json:"size"`
	Started          bool     `json:"started"`
	Tick             uint32   `json:"tick"`
	Connected        int      `json:"connected"`
	Players          []string `json:"players"`
	Spectators       int      `json:"spectators"`
	Desynced         bool     `json:"desynced"`
	DesyncAt         uint32   `json:"desyncAt"`
	LateInputs       uint32   `json:"lateInputs"`
	DroppedInputs    uint32   `json:"droppedInputs"`
	SnapshotRequests uint32   `json:"snapshotRequests"`
}

// Rooms lists rooms, for status pages and tests.
func (s *Service) Rooms() []RoomInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []RoomInfo
	for _, r := range s.rooms {
		c := 0
		for _, sl := range r.slots {
			if sl != nil && sl.connected {
				c++
			}
		}
		out = append(out, RoomInfo{ID: r.id, Size: r.size, Started: r.started, Tick: r.nextTick,
			Connected: c, Players: r.seatNames(), Spectators: len(r.spectators),
			Desynced: r.desynced, DesyncAt: r.desyncTick,
			LateInputs: r.lateInputs, DroppedInputs: r.droppedInputs, SnapshotRequests: r.snapshotRequests})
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
		if sl != nil && sl.connected {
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

// seatNames lists each seat's player name, "" for a seat nobody has taken.
func (r *room) seatNames() []string {
	out := make([]string, len(r.slots))
	for i, sl := range r.slots {
		if sl != nil {
			out[i] = sl.name
		}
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
	errRestarting  = "server restarting"
	errExpired     = "room expired"
)

// refuse sends a fatal error to a peer that did not join and closes it,
// so a refused client cannot sit on the connection retrying.
func refuse(p ports.Peer, text string) {
	send(p, protocol.Error{Text: text})
	p.Close()
}

// minReplayTicks is the fewest ticks played with someone connected that
// make a match worth a replay file. Shorter ones are abandoned lobbies and
// test joins; saving them would let anyone fill the disk by creating and
// leaving rooms. Idle ticks before an empty room closes do not count.
const minReplayTicks = 100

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
		if sl == nil {
			continue // a free seat before the match starts
		}
		if subtle.ConstantTimeCompare([]byte(sl.token), []byte(token)) == 1 && found < 0 {
			found = i
		}
	}
	return found
}

// cleanName keeps printable characters only, so names are safe to show:
// control characters and format characters (bidi overrides, zero-width
// joiners and marks) are dropped, runs of spaces collapse to one, and the
// result is trimmed and capped at MaxNameLen runes.
func cleanName(n string) string {
	out := make([]rune, 0, len(n))
	for _, r := range n {
		if unicode.IsSpace(r) {
			if len(out) == 0 || out[len(out)-1] == ' ' {
				continue
			}
			r = ' '
		} else if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || unicode.Is(unicode.Cf, r) {
			continue
		}
		out = append(out, r)
		if len(out) == protocol.MaxNameLen {
			break
		}
	}
	for len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return string(out)
}

func (s *Service) hello(p ports.Peer, h protocol.Hello) {
	if _, known := s.peers[p]; known {
		return
	}
	if h.Room == "" || len(h.Room) > protocol.MaxNameLen || cleanName(h.Room) != h.Room {
		refuse(p, errBadRoom)
		return
	}
	name := cleanName(h.Name)
	r := s.rooms[h.Room]
	if r == nil {
		if len(s.rooms) >= s.cfg.MaxRooms {
			refuse(p, errServerFull)
			return
		}
		size := int(h.Players)
		if size < 2 {
			size = 2
		}
		if size > sim.MaxPlayers {
			size = sim.MaxPlayers
		}
		r = &room{id: h.Room, size: size, slots: make([]*slotState, size), delay: s.cfg.InputDelay,
			pending: map[uint32][]protocol.BundleInput{},
			hashes:  map[uint32][]hashEntry{}, snapshots: map[uint8][]byte{}}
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
			sl.lagFrom, sl.haveLag = r.nextTick, false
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
	seat := r.freeSeat()
	if h.Spectate || r.started || seat < 0 {
		if len(r.spectators) >= s.cfg.MaxSpectators {
			refuse(p, errRoomFull)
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
		name = "player " + strconv.Itoa(seat+1)
	}
	sl := &slotState{name: name, token: s.newToken(), peer: p, connected: true}
	r.slots[seat] = sl
	slot := uint8(seat)
	s.peers[p] = &member{room: r, slot: slot}
	s.welcome(p, r, slot, sl.token)
	if r.freeSeat() < 0 {
		r.started = true
		r.seed = s.entropy.Uint64()
		r.seal = &sealer{seed: r.seed, names: r.size, cpEvery: s.cfg.CheckpointEvery}
		r.broadcast(protocol.Start{Seed: r.seed, Names: r.names()})
		s.log.Printf("room %s: started with %d players, seed %d", r.id, r.size, r.seed)
	}
}

func (s *Service) welcome(p ports.Peer, r *room, slot uint8, token string) {
	send(p, protocol.Welcome{Slot: slot, Token: token, InputDelay: r.delay,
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
	bundles := r.log
	if cp := r.seal.checkpoint(); cp != nil { // built from r.log, so cp.Tick < len(r.log)
		send(p, *cp)
		bundles = r.log[cp.Tick+1:]
	}
	for _, chunk := range catchupChunks(bundles, catchupChunkBytes) {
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
	// Store and broadcast only commands the sim accepts: garbage would cost
	// log memory and every client's bandwidth, then be dropped anyway.
	if _, err := sim.DecodeCommand(in.Data); err != nil {
		r.droppedInputs++
		return
	}
	if cost := 9 + len(in.Data); sl.logBytes+cost > s.cfg.MaxLogBytes/r.size {
		r.droppedInputs++ // this player's share of the log is used up
		return
	} else {
		sl.logBytes += cost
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
				continue
			}
			if r.lobby++; r.lobby >= s.cfg.LobbyTicks {
				s.expire(r)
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
		r.logBytes += 6
		for _, in := range b.Inputs {
			r.logBytes += 9 + len(in.Data)
		}
		if r.logBytes > s.cfg.MaxLogBytes {
			r.broadcast(protocol.Error{Text: errMatchLength})
			s.closeRoom(r)
			delete(s.rooms, id)
			continue
		}
		r.log = append(r.log, b)
		r.seal.feed(b)
		r.broadcast(b)
		r.nextTick++
		if r.nextTick%sealEvery == 0 {
			z := r.seal
			s.saves.Add(1)
			go func() {
				defer s.saves.Done()
				z.background(s.log)
			}()
		}
		s.adaptDelay(r)
		if old := r.nextTick - 1; old >= s.cfg.HashWindow {
			delete(r.hashes, old-s.cfg.HashWindow)
		}
		if r.anyConnected() {
			r.idle = 0
			r.playedTicks++
		} else if r.idle++; r.idle >= s.cfg.IdleTicks {
			s.closeRoom(r)
			delete(s.rooms, id)
		}
	}
}

func (r *room) anyConnected() bool {
	for _, sl := range r.slots {
		if sl != nil && sl.connected {
			return true
		}
	}
	return false
}

// freeSeat returns the lowest free seat before the match starts, or -1.
// Seats never move, so a Welcome's slot stays true after others leave.
func (r *room) freeSeat() int {
	for i, sl := range r.slots {
		if sl == nil {
			return i
		}
	}
	return -1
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
	if sl := r.slots[m.slot]; h.Tick >= sl.lagFrom {
		sl.sampleLag(int32(r.nextTick - h.Tick - 1))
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
	r.snapshotRequests++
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
	// Lag is self-reported (a client can send its hashes late on purpose,
	// and a throttled background tab does so by accident), so with three
	// or more players the single worst one is ignored and the room follows
	// the second worst. With two there is no majority to trust. A connected
	// player with no sample yet (just reconnected) counts as lag 0, so a
	// reconnect does not hand the room back to its single worst player.
	var first, second int32
	n, sampled := 0, false
	for _, sl := range r.slots {
		if sl == nil || !sl.connected {
			continue
		}
		n++
		if !sl.haveLag {
			continue
		}
		sampled = true
		switch {
		case sl.lagQ > first:
			first, second = sl.lagQ, first
		case sl.lagQ > second:
			second = sl.lagQ
		}
	}
	if !sampled {
		return
	}
	worst := first
	if n >= 3 {
		worst = second
	}
	want := (worst+3)/4 + 1
	if want < int32(s.cfg.MinDelay) {
		want = int32(s.cfg.MinDelay)
	}
	if want > int32(min(s.cfg.MaxDelay, protocol.MaxInputDelay)) {
		want = int32(min(s.cfg.MaxDelay, protocol.MaxInputDelay))
	}
	cur := int32(r.delay)
	// One tick per update either way: a burst of late hashes cannot jump
	// the whole room to MaxDelay at once.
	switch {
	case want > cur:
		want = cur + 1
	case want < cur:
		want = cur - 1
	default:
		return
	}
	r.delay = uint8(want)
	s.log.Printf("room %s: input delay now %d ticks", r.id, want)
	r.broadcast(protocol.Delay{Ticks: r.delay})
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
			// Before the start the seat is freed for the next joiner. The
			// others keep their seats, so no Welcome goes stale.
			r.slots[m.slot] = nil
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
	return z.sealed(rep, s.log)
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
	if !r.started || r.playedTicks < minReplayTicks {
		return
	}
	// Sealing a long match steps the sim over every tick not yet sealed, so
	// it runs off the lock and off the tick loop. Shutdown waits for it.
	name := r.id + "-" + strconv.FormatUint(r.seed, 36) + ".lswr"
	rep, z, id := r.replay(s.cfg.TickRate), r.seal, r.id
	s.saves.Add(1)
	go func() {
		defer s.saves.Done()
		sealed, ok := z.sealed(rep, s.log)
		if !ok {
			s.log.Printf("room %s: replay not saved: it could not be sealed", id)
			return
		}
		if err := s.store.Save(name, sealed.Encode()); err != nil {
			s.log.Printf("room %s: saving replay failed: %v", id, err)
			return
		}
		s.log.Printf("room %s: replay saved as %s (%d ticks)", id, name, len(rep.Bundles))
	}()
}

// expire closes a room that never filled: every peer in it gets "room
// expired" and is closed, and forgotten here. The caller deletes the room.
func (s *Service) expire(r *room) {
	r.broadcast(protocol.Error{Text: errExpired})
	for p, m := range s.peers {
		if m.room == r {
			delete(s.peers, p)
			p.Close()
		}
	}
	s.expiredLobbies++
	s.log.Printf("room %s: expired after %d ticks without filling", r.id, r.lobby)
}

// ExpiredLobbies counts rooms closed because they never filled.
func (s *Service) ExpiredLobbies() uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.expiredLobbies
}

// WaitForSaves blocks until every replay save started so far has finished.
func (s *Service) WaitForSaves() { s.saves.Wait() }

// Shutdown saves replays for every started room and waits for every save
// to finish.
func (s *Service) Shutdown() {
	s.mu.Lock()
	for _, r := range s.rooms {
		r.broadcast(protocol.Error{Text: errRestarting})
		s.closeRoom(r)
	}
	s.mu.Unlock()
	s.saves.Wait()
}
