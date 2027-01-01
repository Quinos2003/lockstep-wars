// Headless end-to-end check: two players run the real sim.wasm in Node,
// talk to a running relay over WebSocket, gather ore, and must agree on
// every state hash. Player 2 disconnects mid-game and reconnects with its
// token, fast-forwarding through the relay's input log.
//
//   go run ./cmd/relay &   then   node client/smoke/smoke.mjs
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import vm from "node:vm";

const here = dirname(fileURLToPath(import.meta.url));
const dist = join(here, "..", "dist");
vm.runInThisContext(readFileSync(join(dist, "wasm_exec.js"), "utf8"));
const wasm = readFileSync(join(dist, "sim.wasm"));
const URL = process.env.RELAY || "ws://127.0.0.1:8080/ws";
const ROOM = "smoke-" + Date.now();

async function loadLSW() {
  const go = new globalThis.Go();
  const ready = new Promise((r) => (globalThis.lswReady = r));
  const { instance } = await WebAssembly.instantiate(wasm, go.importObject);
  go.run(instance);
  await ready;
  return globalThis.lsw;
}

class Player {
  constructor(name, lsw) {
    this.name = name;
    this.lsw = lsw;
    this.hashes = new Map();
    this.token = "";
  }
  connect() {
    return new Promise((resolve) => {
      const ws = new WebSocket(URL);
      ws.binaryType = "arraybuffer";
      this.ws = ws;
      ws.onopen = () => {
        const err = this.lsw.join(ROOM, this.name, 2, this.token, false, 0);
        if (err) throw new Error(this.name + ": join rejected: " + err);
        this.flush();
        resolve();
      };
      ws.onmessage = (ev) => {
        const err = this.lsw.onFrame(new Uint8Array(ev.data));
        if (err) throw new Error(this.name + ": " + err);
      };
    });
  }
  flush() {
    for (const f of this.lsw.takeOutbox()) if (this.ws.readyState === 1) this.ws.send(f);
  }
  pump() {
    // record the hash of every tick as it runs, one tick at a time
    while (this.lsw.advance(1) === 1) {
      const s = JSON.parse(this.lsw.state());
      this.hashes.set(s.tick, s.hash);
      this.token = s.token || this.token;
    }
    this.flush();
  }
  state() {
    return JSON.parse(this.lsw.state());
  }
  gather() {
    const s = this.state();
    if (s.phase !== "playing") return;
    const mine = (s.entities || []).filter((e) => e.owner === s.slot && e.kind === "drone" && e.order === "idle");
    const hub = (s.entities || []).find((e) => e.owner === s.slot && e.kind === "hub");
    const ores = (s.entities || []).filter((e) => e.kind === "ore");
    if (!mine.length || !hub || !ores.length) return;
    ores.sort((a, b) => Math.hypot(a.x - hub.x, a.y - hub.y) - Math.hypot(b.x - hub.x, b.y - hub.y));
    this.lsw.issue(JSON.stringify({ kind: "gather", units: mine.map((e) => e.id), target: ores[0].id }));
    this.flush();
  }
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function compare(a, b) {
  let common = 0;
  for (const [tick, h] of a.hashes) {
    if (b.hashes.has(tick)) {
      common++;
      if (b.hashes.get(tick) !== h) throw new Error(`hash mismatch at tick ${tick}`);
    }
  }
  return common;
}

const a = new Player("ana", await loadLSW());
const b = new Player("bo", await loadLSW());
await a.connect();
await b.connect();

const t0 = Date.now();
let reconnected = false;
while (Date.now() - t0 < 16000) {
  a.pump();
  b.pump();
  if ((Date.now() - t0) % 1000 < 25) {
    a.gather();
    b.gather();
  }
  if (!reconnected && Date.now() - t0 > 6000) {
    reconnected = true;
    const before = b.state().tick;
    b.ws.close();
    await sleep(2000);
    b.lsw = await loadLSW(); // fresh WASM instance, like a page reload
    await b.connect();
    await sleep(300);
    b.pump();
    console.log(`reconnect: was at tick ${before}, fast-forwarded to tick ${b.state().tick}`);
  }
  await sleep(20);
}

const sa = a.state();
const sb = b.state();
const common = compare(a, b);
console.log(`ticks: ana=${sa.tick} bo=${sb.tick}, ${common} ticks compared, all hashes equal`);
console.log(`ore: ana=${sa.players[0].ore} bo=${sb.players[1].ore}`);
if (sa.desync || sb.desync) throw new Error("desync reported: " + JSON.stringify(sa.desync || sb.desync));
if (sa.tick < 120 || common < 100) throw new Error("game did not progress");
if (sa.players[0].ore <= 200 || sb.players[1].ore <= 200) throw new Error("no ore gathered");
console.log("SMOKE OK");
process.exit(0);
