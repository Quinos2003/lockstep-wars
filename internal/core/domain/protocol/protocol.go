// Package protocol defines the messages exchanged between clients and the
// relay and their binary encoding: one type byte, then a little-endian
// payload. Command bytes inside Input and Bundle are opaque here; only the
// sim decodes them.
package protocol

import (
	"errors"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/codec"
)

// Type identifies a message.
type Type uint8

const (
	TypeHello Type = iota + 1
	TypeWelcome
	TypeStart
	TypeInput
	TypeBundle
	TypeHash
	TypeSnapshotRequest
	TypeSnapshot
	TypeDesyncReport
	TypeCatchup
	TypeError
	TypeCheckpoint
	TypeDelay
)

// Spectator is the slot value given to observers.
const Spectator uint8 = 255

// Limits that keep a hostile peer from making the relay allocate a lot.
const (
	MaxCommandBytes  = 1024
	MaxNameLen       = 32
	MaxSnapshotBytes = 1 << 20
)

// Message is any protocol message.
type Message interface {
	Type() Type
	encode(w *codec.W)
}

// Hello is the first message a client sends.
type Hello struct {
	Room     string
	Name     string
	Players  uint8 // room size wanted if the room is new
	Token    string
	Spectate bool
}

// Welcome assigns a slot.
type Welcome struct {
	Slot       uint8
	Token      string
	InputDelay uint8
	TickRate   uint8
	Players    uint8
}

// Start begins (or, for a reconnect, describes) the match.
type Start struct {
	Seed  uint64
	Names []string
}

// Input is one command for a target tick.
type Input struct {
	Tick uint32
	Seq  uint32
	Data []byte
}

// BundleInput is one player's command inside a bundle.
type BundleInput struct {
	Player uint8
	Seq    uint32
	Data   []byte
}

// Bundle is the authoritative input list for one tick.
type Bundle struct {
	Tick   uint32
	Inputs []BundleInput
}

// Hash reports a client's state hash after a tick.
type Hash struct {
	Tick uint32
	Hash uint64
}

// SnapshotRequest asks for the state at a tick.
type SnapshotRequest struct{ Tick uint32 }

// Snapshot is an encoded world state.
type Snapshot struct {
	Tick uint32
	Data []byte
}

// DesyncReport describes the first divergence.
type DesyncReport struct {
	Tick  uint32
	Lines []string
}

// Catchup carries every bundle so far for a reconnect or late join.
type Catchup struct{ Bundles []Bundle }

// Checkpoint is a verified world state sent before a Catchup, so a
// reconnecting or late-joining client restores it and only replays the
// bundles after it.
type Checkpoint struct {
	Tick uint32 // the tick this state was produced by
	Data []byte
}

// Delay tells clients the input delay (ticks) to use for new commands.
// It only changes how far ahead clients schedule; the relay still decides
// which tick every input lands on, so it cannot affect determinism.
type Delay struct{ Ticks uint8 }

// Error is a fatal error from the relay.
type Error struct{ Text string }

func (Hello) Type() Type           { return TypeHello }
func (Welcome) Type() Type         { return TypeWelcome }
func (Start) Type() Type           { return TypeStart }
func (Input) Type() Type           { return TypeInput }
func (Bundle) Type() Type          { return TypeBundle }
func (Hash) Type() Type            { return TypeHash }
func (SnapshotRequest) Type() Type { return TypeSnapshotRequest }
func (Snapshot) Type() Type        { return TypeSnapshot }
func (DesyncReport) Type() Type    { return TypeDesyncReport }
func (Catchup) Type() Type         { return TypeCatchup }
func (Error) Type() Type           { return TypeError }
func (Checkpoint) Type() Type      { return TypeCheckpoint }
func (Delay) Type() Type           { return TypeDelay }

func (m Hello) encode(w *codec.W) {
	w.Str(m.Room)
	w.Str(m.Name)
	w.U8(m.Players)
	w.Str(m.Token)
	w.Bool(m.Spectate)
}

func (m Welcome) encode(w *codec.W) {
	w.U8(m.Slot)
	w.Str(m.Token)
	w.U8(m.InputDelay)
	w.U8(m.TickRate)
	w.U8(m.Players)
}

func (m Start) encode(w *codec.W) {
	w.U64(m.Seed)
	w.U8(uint8(len(m.Names)))
	for _, n := range m.Names {
		w.Str(n)
	}
}

func (m Input) encode(w *codec.W) {
	w.U32(m.Tick)
	w.U32(m.Seq)
	w.Bytes(m.Data)
}

func (m Bundle) encode(w *codec.W) { EncodeBundle(w, m) }

// EncodeBundle writes a bundle body; replays reuse it.
func EncodeBundle(w *codec.W, m Bundle) {
	w.U32(m.Tick)
	w.U16(uint16(len(m.Inputs)))
	for _, in := range m.Inputs {
		w.U8(in.Player)
		w.U32(in.Seq)
		w.Bytes(in.Data)
	}
}

func (m Hash) encode(w *codec.W) {
	w.U32(m.Tick)
	w.U64(m.Hash)
}

func (m SnapshotRequest) encode(w *codec.W) { w.U32(m.Tick) }

func (m Snapshot) encode(w *codec.W) {
	w.U32(m.Tick)
	w.Bytes(m.Data)
}

func (m DesyncReport) encode(w *codec.W) {
	w.U32(m.Tick)
	w.U32(uint32(len(m.Lines)))
	for _, l := range m.Lines {
		w.Str(l)
	}
}

func (m Catchup) encode(w *codec.W) {
	w.U32(uint32(len(m.Bundles)))
	for _, b := range m.Bundles {
		EncodeBundle(w, b)
	}
}

func (m Error) encode(w *codec.W) { w.Str(m.Text) }

func (m Delay) encode(w *codec.W) { w.U8(m.Ticks) }

func (m Checkpoint) encode(w *codec.W) {
	w.U32(m.Tick)
	w.Bytes(m.Data)
}

// Encode serialises a message with its type byte.
func Encode(m Message) []byte {
	var w codec.W
	w.U8(uint8(m.Type()))
	m.encode(&w)
	return w.B
}

// ErrBadMessage is returned for malformed frames.
var ErrBadMessage = errors.New("protocol: bad message")

// DecodeBundle reads a bundle body.
func DecodeBundle(r *codec.R) Bundle {
	var b Bundle
	b.Tick = r.U32()
	n := int(r.U16())
	for i := 0; i < n && r.Err == nil; i++ {
		b.Inputs = append(b.Inputs, BundleInput{Player: r.U8(), Seq: r.U32(), Data: r.Bytes()})
	}
	return b
}

// Decode parses a frame.
func Decode(b []byte) (Message, error) {
	r := codec.R{B: b}
	t := Type(r.U8())
	var m Message
	switch t {
	case TypeHello:
		m = Hello{Room: r.Str(), Name: r.Str(), Players: r.U8(), Token: r.Str(), Spectate: r.Bool()}
	case TypeWelcome:
		m = Welcome{Slot: r.U8(), Token: r.Str(), InputDelay: r.U8(), TickRate: r.U8(), Players: r.U8()}
	case TypeStart:
		s := Start{Seed: r.U64()}
		n := int(r.U8())
		for i := 0; i < n && r.Err == nil; i++ {
			s.Names = append(s.Names, r.Str())
		}
		m = s
	case TypeInput:
		in := Input{Tick: r.U32(), Seq: r.U32(), Data: r.Bytes()}
		if len(in.Data) > MaxCommandBytes {
			return nil, ErrBadMessage
		}
		m = in
	case TypeBundle:
		m = DecodeBundle(&r)
	case TypeHash:
		m = Hash{Tick: r.U32(), Hash: r.U64()}
	case TypeSnapshotRequest:
		m = SnapshotRequest{Tick: r.U32()}
	case TypeSnapshot:
		s := Snapshot{Tick: r.U32(), Data: r.Bytes()}
		if len(s.Data) > MaxSnapshotBytes {
			return nil, ErrBadMessage
		}
		m = s
	case TypeDesyncReport:
		d := DesyncReport{Tick: r.U32()}
		n := r.U32()
		for i := uint32(0); i < n && r.Err == nil; i++ {
			d.Lines = append(d.Lines, r.Str())
		}
		m = d
	case TypeCatchup:
		var c Catchup
		n := r.U32()
		for i := uint32(0); i < n && r.Err == nil; i++ {
			c.Bundles = append(c.Bundles, DecodeBundle(&r))
		}
		m = c
	case TypeError:
		m = Error{Text: r.Str()}
	case TypeDelay:
		m = Delay{Ticks: r.U8()}
	case TypeCheckpoint:
		c := Checkpoint{Tick: r.U32(), Data: r.Bytes()}
		if len(c.Data) > MaxSnapshotBytes {
			return nil, ErrBadMessage
		}
		m = c
	default:
		return nil, ErrBadMessage
	}
	if err := r.Done(); err != nil {
		return nil, ErrBadMessage
	}
	return m, nil
}
