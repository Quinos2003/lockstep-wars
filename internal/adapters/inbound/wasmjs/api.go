package wasmjs

import (
	"errors"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/replay"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

// MaxAdvancePerCall caps the ticks one advance call runs. WASM shares the
// page's main thread, so a reconnect to a long match must be fast-forwarded
// across animation frames (showing progress from pending) rather than in
// one call that freezes the tab.
const MaxAdvancePerCall = 50

// MaxSeekPerCall caps the ticks one replaySeek call simulates; the client
// calls it again each frame until it returns 0, so a long seek never
// freezes the tab.
const MaxSeekPerCall = 300

// MaxReplayBytes bounds a replay handed in from JavaScript (a local file
// or a download). The relay's input log is capped at 16 MiB.
const MaxReplayBytes = 32 << 20

// ErrBadArgs is returned for arguments outside what the bridge accepts.
var ErrBadArgs = errors.New("wasmjs: bad arguments")

// API is the platform-independent half of the JS bridge: every check on
// values coming from JavaScript lives here, so it is tested on the host.
// bridge_js.go only converts js.Values and calls these methods.
type API struct {
	S  *session.Session
	RP *replay.Player // set in replay mode
}

// NewAPI returns an API with an idle session.
func NewAPI() *API { return &API{S: session.New(session.Options{})} }

// Join starts a fresh session for a new connection and queues its Hello.
// The client calls it once per websocket connection; a second call drops
// the previous session and its unsent frames, which is what a reconnect
// wants (the relay replies with Start and a full Catchup).
func (a *API) Join(room, name string, players int, token string, spectate bool, corruptAt int) error {
	if players < 0 || players > sim.MaxPlayers || corruptAt < 0 || corruptAt >= protocol.MaxMatchTicks ||
		len(room) > protocol.MaxNameBytes || len(name) > protocol.MaxNameBytes || len(token) > protocol.MaxTokenLen {
		return ErrBadArgs
	}
	a.S = session.New(session.Options{DebugCorruptAtTick: uint32(corruptAt)})
	a.RP = nil
	a.S.Join(room, name, uint8(players), token, spectate)
	return nil
}

// Issue converts a client command and issues it, split into chunks of at
// most sim.MaxCmdUnits units. A selection can hold at most sim.MaxUnits
// units (one player's cap). It returns the first error, so the UI knows
// when an order did not go out.
func (a *API) Issue(c CommandArgs) error {
	if len(c.Units) > sim.MaxUnits {
		return ErrBadArgs
	}
	cmds, err := ToCommands(c)
	if err != nil {
		return err
	}
	for _, c := range cmds {
		if err := a.S.Issue(c); err != nil {
			return err
		}
	}
	return nil
}

// Advance runs up to n ticks, at most MaxAdvancePerCall.
func (a *API) Advance(n int) int {
	return a.S.Advance(min(max(n, 0), MaxAdvancePerCall))
}

// LoadReplay decodes a replay file and switches to replay mode.
func (a *API) LoadReplay(b []byte) error {
	if len(b) > MaxReplayBytes {
		return ErrBadArgs
	}
	r, err := replay.Decode(b)
	if err != nil {
		return err
	}
	a.RP = replay.NewPlayer(r)
	return nil
}

// ReplayStep plays up to n replay ticks, at most MaxAdvancePerCall, and
// returns how many ran (0 at the end or outside replay mode).
func (a *API) ReplayStep(n int) int {
	if a.RP == nil {
		return 0
	}
	return a.RP.Step(min(max(n, 0), MaxAdvancePerCall))
}

// ReplaySeek moves toward tick t, simulating at most MaxSeekPerCall ticks,
// and returns how many ticks are still to go.
func (a *API) ReplaySeek(t int) int {
	if a.RP == nil {
		return 0
	}
	return a.RP.SeekToward(t, MaxSeekPerCall)
}
