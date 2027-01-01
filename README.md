# Lockstep Wars

A small real-time strategy game for 2 to 6 players online, built to exercise one idea properly: a **deterministic lockstep simulation** written once in Go and run, bit-for-bit identical, on every client (compiled to WebAssembly in the browser) with a thin relay server in the middle that only ever forwards inputs.

All names, units and art are original. Everything is drawn with simple shapes.

---

## 1. Concept

Each player starts with a **Hub** and a few **Drones** on a grid map scattered with **Ore** crystals. Drones mine Ore, Ore buys buildings and units, units fight. The last player with buildings standing wins.

The game is deliberately small. The interesting part is the engineering underneath:

- every client runs the full simulation from the same seed and the same ordered inputs
- no game state ever crosses the network, only player commands
- a single bad float, map iteration or goroutine race would desync the game, so the code is structured to make that impossible and tests prove it

## 2. Gameplay

| Thing | Shape | Role |
|---|---|---|
| Hub | large square | Main base. Trains Drones. Drop-off point for Ore. |
| Foundry | square with notch | Built by a Drone. Trains Wardens and Sparks. |
| Drone | small circle | Worker. Mines Ore, builds Foundries, weak in a fight. |
| Warden | triangle | Melee fighter. High HP, short range. |
| Spark | diamond | Ranged fighter. Low HP, long range. |
| Ore | hexagon | Finite resource node. |

Controls (browser client):

- left-drag: box-select your units; left-click: select one
- right-click ground: move; right-click Ore: gather (Drones); right-click enemy: attack
- `B` then left-click: selected Drone builds a Foundry there
- `Q`: Hub trains a Drone; `W` / `E`: Foundry trains a Warden / Spark
- `S`: stop

**Fog of war**: each player sees only tiles inside the sight radius of their own units and buildings. Tiles seen before stay "explored" (terrain shown, enemies hidden). Fog is presentation only: in lockstep every client simulates the whole world, so everything (enemy positions, every player's ore) is in each browser's memory and a modified client can read it. Do not build hidden-information features on it; the UI hides other players' ore and unseen enemies, but that is a courtesy, not security.

**Victory**: a player is eliminated when they have no buildings left. Last player standing wins.

## 3. Lockstep design

```
 browser tab A                     relay                     browser tab B
 ┌───────────────┐            ┌──────────────┐            ┌───────────────┐
 │ TS renderer   │            │ room clock   │            │ TS renderer   │
 │      ▲        │  Input(t+d)│ 10 turns/s   │ Input(t+d) │      ▲        │
 │ Go sim (WASM) │ ─────────► │ orders input │ ◄───────── │ Go sim (WASM) │
 │      ▲        │            │ per tick     │            │      ▲        │
 │      └─Bundle(t)◄──────────│ Bundle(t)    │──────────► Bundle(t)┘      │
 │  Hash(t) ─────┼──────────► │ compare      │ ◄──────────┼── Hash(t)     │
 └───────────────┘            └──────────────┘            └───────────────┘
```

- The sim advances in fixed **ticks** (10 per second). A tick only runs when the client holds the relay's **Bundle** for that tick: the full, ordered list of every player's commands for it.
- A command issued during tick `t` is scheduled for tick `t + d` where `d` is the **input delay** (starts at 3 ticks = 300 ms). That hides network latency: by the time tick `t + d` is due, the bundle has usually arrived.
- The delay **adapts**: the relay measures each player's lag in ticks (relay closes tick `t`, that player's hash for `t` arrives `n` ticks later), smooths it, and every 2 s moves the room delay one tick toward the worst lag plus one tick, between 2 and 10. Lag is self-reported, so with three or more players the single worst one is ignored (the room follows the second worst); in a 2-player room a client that reports late, deliberately or from a throttled background tab, can still raise the delay for both, by one tick per 2 s. Clients only use it to choose target ticks; the relay still decides where every input lands, so it cannot cause a desync.
- The **relay is the single source of ordering**. It closes tick `t` on its own clock and broadcasts the bundle, even if some player sent nothing. An input that arrives after its tick closed is moved to the next open tick. Late inputs therefore cost that player a little responsiveness, never a desync, and one slow player never stalls the room.
- Clients buffer bundles that arrive early and stall rendering (not the relay) if a bundle is late.
- Inside a bundle, commands are sorted by `(player, sequence)` before the sim sees them, so arrival order on the wire never matters.

### Determinism rules (enforced in code and tests)

1. **No floats in the sim.** All positions, speeds, distances and timers are fixed-point. An architecture test fails the build if any package under `internal/core` mentions `float32`, `float64` or imports `math`.
2. **Fixed-point is Q16.16 in an `int64`.** `Mul` is `(a*b) >> 16`, `Div` is `(a << 16) / b`, both using Go's defined integer semantics (arithmetic shift, truncating division). `Sqrt` is an integer bit-by-bit square root. Ranges are compared squared to avoid `Sqrt` on the hot path.
3. **Deterministic RNG.** A seeded xorshift64* generator lives inside the world state, is advanced only by the sim, and its state is part of the hash.
4. **Stable iteration order.** Entities live in a slice sorted by ID. No Go `map` is ranged over anywhere in the sim. New IDs come from a counter. Deaths are collected and removed at the end of the tick.
5. **No concurrency in the sim.** One goroutine steps a world. The determinism test runs many worlds in parallel goroutines and checks they agree, which also proves there is no shared global state.
6. **Deterministic pathfinding.** A* on the tile grid with integer costs (10 straight, 14 diagonal), no corner cutting, and a heap ordered by `(f, h, tile index)` so ties always break the same way.
7. **No wall clock, no I/O.** The sim takes inputs and a tick number, nothing else.

## 4. Desync detection

- After every tick each client hashes the full world state (FNV-1a 64 over a canonical byte encoding: tick, RNG state, players, every entity field in ID order) and sends `Hash(tick, h)` to the relay.
- The relay compares hashes per tick across players. The **first** tick where they differ is the first diverging tick, because hashes are checked in order.
- On mismatch the relay asks every player for its **state snapshot** of that tick (clients keep a ring buffer of recent snapshots), decodes them with the same Go domain code, and produces a **desync report**: first diverging tick plus a per-entity field diff (`entity 17 hp: 40 vs 38`, `entity 22 missing on p2`).
- The report is broadcast to clients (shown as a banner) and logged by the relay.
- A debug switch (`?desync=<tick>` in the client URL) corrupts one entity on purpose so the whole path can be demoed.

## 5. Protocol

WebSocket, binary frames. Each frame is a 1-byte message type followed by a little-endian payload. The relay never decodes command payloads: commands are opaque bytes to it.

| Dir | Message | Payload |
|---|---|---|
| C→S | `Hello` | room, player name, players wanted, resume token (optional), spectate flag |
| S→C | `Welcome` | your slot, resume token, input delay, tick rate |
| S→C | `Start` | seed, player count, player names |
| C→S | `Input` | target tick, command bytes |
| S→C | `Bundle` | tick, list of `(player, command bytes)` |
| C→S | `Hash` | tick, 64-bit hash |
| S→C | `SnapshotRequest` | tick |
| C→S | `Snapshot` | tick, encoded world snapshot |
| S→C | `Delay` | new input delay in ticks |
| S→C | `DesyncReport` | tick, human-readable diff |
| S→C | `Checkpoint` | relay-built state snapshot to restore before catching up |
| S→C | `Catchup` | bundles after the checkpoint (or all, if none yet) |

### Reconnect and late join

The relay keeps the full ordered bundle log for each room. A reconnecting player (resume token) or a late-joining spectator receives `Start` plus `Catchup`, rebuilds the world from the seed, and **fast-forwards** by stepping through every logged bundle without rendering. Because the sim is deterministic the result is identical to the live state; its next hash proves it.

**Checkpoints** keep that cost flat in long matches. Every 30 s of game time the relay keeps the encoded state its own replay sealer reached by stepping the input log. No client ever supplies it, so no player can plant a state for others to restore. A reconnect or late join then gets `Start`, `Checkpoint` and only the bundles after it: the client restores the world from the snapshot (`sim.Restore`, which re-encodes to the exact same bytes) and replays at most one interval. Fog-of-war exploration history is not part of the state, so a restored client starts with only its current vision explored.

### Replays

A replay is the input log: header (seed, players, tick rate) plus every bundle. Rerunning it through the sim reproduces the match exactly. The relay writes one replay file per finished room; files are a few KB per minute. The lobby can open a local `.lswr` file, and lists saved replays when the relay runs with `-replays-api` (`/api/replays`, files under `/replays/`; off by default because replays carry player names). The viewer runs the log through the same WASM sim with play/pause, 0.5x to 16x speed, a seek bar and any player's perspective. Seeks are spread across frames (at most 300 ticks simulated per call); backwards seeks restore a keyframe, saved every 300 ticks, or spaced wider on long replays so there are at most 128.

## 6. Architecture

Go, hexagonal. The core holds all game and lockstep logic and imports only the standard library (no `net`, `os`, `syscall/js` or third-party packages); an architecture test enforces this.

```
cmd/
  relay/            composition root: WebSocket server + static client files
  wasm/             composition root: sim + client session compiled to WASM
internal/core/
  domain/fixed      Q16.16 fixed-point math
  domain/rng        deterministic xorshift64*
  domain/sim        world, entities, commands, A*, combat, fog, hashing, snapshots, diff
  domain/protocol   wire messages and binary codec
  domain/replay     replay format
  ports/            interfaces the services need (Peer, ReplayStore, Logger, Entropy)
  service/relay     rooms, turn ordering, hash checks, desync reports, catch-up
  service/session   client-side lockstep: input delay, bundle buffer, hashing, snapshots
internal/adapters/
  inbound/ws        WebSocket handler driving the relay service
  inbound/wasmjs    syscall/js bridge exposing the session to TypeScript
  outbound/replayfs replay files on disk
  outbound/entropy  crypto/rand seeds and resume tokens
client/             TypeScript canvas renderer + input handling
```

The browser runs exactly the Go code the tests run. TypeScript only draws state and forwards bytes between the WebSocket and the WASM module.

The WASM build avoids `encoding/json`, `fmt`, `reflect`, `os` and `time` (the bridge writes its JSON by hand and the codec writes bytes by hand), which halves it: 4.7 MB to 2.3 MB, 0.67 MB gzipped. The relay serves the precompressed copy when the browser accepts gzip. An archtest keeps those packages out. TinyGo would shrink it further but is not required.

## 7. Phases

1. **Spec** (this README).
2. **Core**: fixed-point, RNG, sim (move, gather, build, train, combat, fog), A*, hashing. Determinism and fixed-point tests.
3. **Lockstep**: protocol, relay service, client session, desync detection, replays, reconnect fast-forward. Tests for each.
4. **Browser**: WASM build, TS canvas client, two tabs playable locally.
5. **Polish**: flow fields for large group moves, unit separation, minimap, lobby UI, spectator UI, replay viewer.
6. **Hosting**: Fly.io in Mumbai, replay storage, basic metrics.

## 8. Hosting (Fly.io, Mumbai `bom`)

One small Fly machine runs the relay and serves the static client (HTML, JS, WASM). The relay holds rooms in memory, so one machine is the unit of scale; a room never spans machines. Replays go to a Fly volume (or object storage later).

Rough monthly cost, at about ₹85 per USD:

| Item | Size | ₹ / month |
|---|---|---|
| Machine | shared-cpu-1x, 256 MB, always on | ~₹170 |
| Volume | 1 GB for replays | ~₹15 |
| Bandwidth | relay traffic is tiny: about 1 KB/s per player in play; a few GB/month at hobby scale | ~₹50 to ₹150 |
| **Total** | | **~₹250 to ₹350** |

Upgrading to 512 MB adds about ₹100. Scaling to zero when idle (`auto_stop_machines`) cuts the machine line substantially for a hobby deployment.

### Deploying (manual; nothing deploys automatically)

The repo has a multi-stage `Dockerfile` (Go relay + WASM, Node client build, distroless runtime, about 19 MB as measured on the branch that first built it) and a `fly.toml` for `bom`:

```
docker build -t lockstep-wars .          # local image; run with -p 127.0.0.1:8080:8080
fly launch --no-deploy --copy-config     # once, pick an app name
fly volumes create replays --region bom --size 1
fly deploy
fly scale count 1                        # rooms live in memory: one machine
```

- The relay listens on `127.0.0.1:8080` by default; the image sets `ADDR=0.0.0.0:8080` because inside a container the port must be reachable from the Fly proxy.
- Replays go to the `replays` volume at `/data/replays` and survive restarts and scale-to-zero.
- `ALLOWED_ORIGINS` (comma-separated hosts) is only needed if the client is served from another domain; same-origin WebSockets are always accepted.
- `auto_stop_machines` stops the machine when no connections remain; an open game keeps it running.
- `CLIENT_IP_HEADER=Fly-Client-IP` makes the per-IP connection limits use the player's address instead of Fly's proxy; without it every player shares one limit.
- `kill_timeout` is 20 s so a shutdown can save every open room's replay and tell clients before the machine stops.
- `REPLAY_MAX_BYTES` (700 MiB) keeps the replay budget under the 1 GB volume; oldest replays are pruned after each save.
- Fly's connection limits (300 soft / 400 hard) sit just above what 24 rooms can use; the relay's per-IP limits apply underneath.
- `MAX_ROOMS=24` on a 512 MB shared-cpu-1x machine: each room's input log is capped at 16 MiB, and each started room's replay sealer costs about 0.6% of a core.
- The lobby's room list and the replay list are off (`ROOMS_API`, `REPLAYS_API`), since they publish room and player names; players join by room name. Set them to `1` in `fly.toml` for a public relay.
- The image runs as root: Fly mounts the volume root-owned and distroless has no shell to fix ownership at start. The relay needs no other privileges.

## 9. Running locally

Requires Go 1.26+ and Node 20+.

```
make test      # go vet (host + js/wasm) and go test -race ./...
make client    # builds sim.wasm + TS bundle into client/dist
make run       # relay on http://127.0.0.1:8080 (set ADDR to change)
make smoke     # with the relay running: two headless WASM players, incl. a reconnect
```

Open two tabs at `http://127.0.0.1:8080/?room=demo&players=2`. Add `&desync=50` to one tab to force a desync at tick 50 and see the report; open a third tab on the same room to spectate (late join fast-forward).

## License

MIT
