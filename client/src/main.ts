import { Camera } from "./camera";
import { Input } from "./input";
import { attachCameraControls, Minimap } from "./minimap";
import { runLobby } from "./lobby";
import { runReplay } from "./replay";
import { loadWasm } from "./wasm";
import { Net } from "./net";
import { Pacer, runFor } from "./pace";
import { COLORS, Renderer, TILE } from "./render";
import { CommandJSON, MapView, StateView } from "./types";

const params = new URLSearchParams(location.search);
// URL parameters are user input: numbers are forced to integers in range,
// since the bridge rejects anything else.
const intParam = (name: string, def: number, lo: number, hi: number): number => {
  const v = Math.floor(Number(params.get(name)));
  return Number.isFinite(v) ? Math.max(lo, Math.min(hi, v)) : def;
};
const join = {
  room: params.get("room") || "demo",
  name: params.get("name") || "player-" + Math.floor(Math.random() * 1000),
  players: intParam("players", 2, 2, 6),
  spectate: params.get("spectate") === "1",
  // ?desync=N corrupts this client's state at tick N to demo desync
  // detection, which shows a report on every player's screen, so it only
  // works together with ?debug=1.
  desyncAt: params.get("debug") === "1" ? intParam("desync", 0, 0, 100000) : 0,
};

const $ = (id: string) => document.getElementById(id)!;

async function boot(): Promise<void> {
  await loadWasm();

  const canvas = $("view") as HTMLCanvasElement;
  const renderer = new Renderer(canvas.getContext("2d")!);
  const net = new Net(join);
  const camera = new Camera(canvas.width, canvas.height, canvas.width, canvas.height);
  attachCameraControls(canvas, camera);
  let minimap: Minimap | null = null;
  let notice = "";
  let noticeUntil = 0;
  const input = new Input(canvas, camera, (c: CommandJSON) => {
    if (!net.connected()) {
      // The relay cannot get it, so say so rather than appear to obey.
      notice = "not connected: order not sent";
      noticeUntil = performance.now() + 3000;
      return;
    }
    const err = window.lsw.issue(c);
    if (err) {
      // Show it: the order did not go out, so the units will not move.
      notice = "order not sent: " + err;
      noticeUntil = performance.now() + 3000;
    }
    net.flush();
  });
  net.onStatus = () => ($("net").dataset.status = net.status);

  // Spectators pick whose fog of war to look through (0 = everyone).
  const viewSel = $("viewas") as HTMLSelectElement;
  let viewOptions = -1;
  const setView = (p: number): void => {
    window.lsw.viewAs(p);
    viewSel.value = String(p);
  };
  viewSel.onchange = () => setView(Number(viewSel.value));
  window.addEventListener("keydown", (e) => {
    if (join.spectate || $("spectator").style.display !== "none") {
      const n = Number(e.key);
      if (e.key.length === 1 && e.key >= "0" && e.key <= "6") setView(n - 1);
    }
  });
  const updateSpectator = (s: StateView): void => {
    const panel = $("spectator");
    if (s.slot >= 0 || s.phase !== "playing") {
      panel.style.display = "none";
      return;
    }
    panel.style.display = "block";
    const names = (s.players ?? []).map((p) => p.name);
    if (viewOptions !== names.length) {
      viewOptions = names.length;
      const all = document.createElement("option");
      all.value = "-1";
      all.textContent = "everyone (no fog)";
      const opts = names.map((n, i) => {
        const o = document.createElement("option");
        o.value = String(i);
        o.textContent = `${i + 1}: ${n}`;
        return o;
      });
      viewSel.replaceChildren(all, ...opts);
    }
    if (document.activeElement !== viewSel && viewSel.value !== String(s.viewAs)) viewSel.value = String(s.viewAs);
  };
  net.connect();

  let map: MapView | null = null;
  let lastHud = 0;
  let tickTimes: number[] = [];
  let s: StateView | null = null;
  let polledAt = 0;

  // step runs buffered ticks for up to budgetMs. WASM shares the main
  // thread and one advance call does not yield, so the pacer sizes each
  // call from the measured cost of a tick; a long backlog (reconnect, late
  // join) is fast-forwarded a slice per frame instead of freezing the tab.
  const pacer = new Pacer();
  const step = (budgetMs: number): number => {
    const total = runFor(pacer, (n) => window.lsw.advance(n), budgetMs);
    if (total > 0) {
      const now = performance.now();
      for (let i = 0; i < Math.min(total, 20); i++) tickTimes.push(now);
      tickTimes = tickTimes.filter((t) => now - t < 2000);
    }
    net.flush();
    return total;
  };

  // Background tabs get no animation frames; keep executing ticks so the
  // hash reports keep flowing and the client never falls far behind.
  setInterval(() => {
    if (document.hidden) step(20);
  }, 500);

  const frame = (): void => {
    const ran = step(8); // about half a 60 fps frame
    // state() serialises every visible entity, so read it only when a tick
    // ran (at most the tick rate) or every 250 ms for lobby and HUD
    // changes; the renderer interpolates positions between ticks.
    const now0 = performance.now();
    if (!s || ran > 0 || now0 - polledAt > 250) {
      s = JSON.parse(window.lsw.state()) as StateView;
      polledAt = now0;
    }
    if (s.token) net.saveToken(s.token);
    if (!map && s.phase === "playing") {
      const m = window.lsw.map();
      if (m) {
        map = JSON.parse(m) as MapView;
        renderer.setMap(map);
        camera.worldW = map.w * TILE;
        camera.worldH = map.h * TILE;
        camera.clamp();
        minimap = new Minimap($("minimap") as HTMLCanvasElement, map, camera);
      }
    }
    input.update(s);
    updateSpectator(s);
    const fog = s.phase === "playing" ? window.lsw.fog() : null;
    const ghost = input.buildMode ? { tx: input.mouseTile[0], ty: input.mouseTile[1], size: 2 } : null;
    if (map) renderer.draw(s, fog, map.w, input.selected, ghost, input.box(), camera);
    minimap?.draw(s, fog);
    const now = performance.now();
    if (now - lastHud > 200) {
      lastHud = now;
      hud(s, net.status, tickTimes.length / 2);
    }
    requestAnimationFrame(frame);
  };
  requestAnimationFrame(frame);

  function hud(s: StateView, status: string, tps: number): void {
    const me = s.slot >= 0 ? `slot ${s.slot}` : s.viewAs >= 0 ? `spectating as ${s.players?.[s.viewAs]?.name ?? "?"}` : "spectating";
    let banner = `room ${join.room} · ${me}`;
    if (s.phase === "lobby") banner = `waiting for players (${s.roomSize} needed)…`;
    if (s.phase === "connecting") banner = "connecting…";
    if (s.error) banner = s.error === "server restarting" ? "server restarted: reload to rejoin" : "error: " + s.error;
    if (s.winner >= 0) banner = s.winner === s.slot ? "victory" : `${s.players?.[s.winner]?.name ?? "?"} wins`;
    else if (s.slot >= 0 && s.players && !s.players[s.slot]?.alive) banner = "defeated";
    if (s.phase === "playing" && s.pending > 50) banner = `catching up: ${s.pending} ticks to go…`;
    if (input.buildMode) banner += " · placing Foundry (150 ore)";
    if (performance.now() < noticeUntil) banner += " · " + notice;
    $("banner").textContent = banner;

    // Server-provided strings (player names, desync lines) only ever go
    // into textContent, never innerHTML.
    const rows = (s.players ?? []).map((p, i) => {
      const row = document.createElement("div");
      const sw = document.createElement("span");
      sw.className = "sw";
      sw.style.background = COLORS[i % COLORS.length];
      row.append(sw);
      row.append(
        p.name +
          (i === s.slot ? " (you)" : "") +
          (p.alive ? "" : " ✝") +
          (i === s.slot || s.slot < 0 ? ` · ore ${p.ore}` : ""),
      );
      return row;
    });
    $("players").replaceChildren(...rows);

    $("net").textContent =
      `ws: ${status}\ntick ${s.tick} · ${tps.toFixed(1)} ticks/s\n` + `buffered ${s.pending} · input delay ${s.delay} (${s.delay * 100} ms)\nhash ${s.hash || "-"}`;

    const sel = (s.entities ?? []).filter((e) => input.selected.has(e.id));
    $("sel").textContent = sel.length
      ? sel
          .slice(0, 8)
          .map((e) => `${e.kind} #${e.id} hp ${e.hp}/${e.maxHp} · ${e.order}${e.queue ? ` · queue ${e.queue}` : ""}`)
          .join("\n") + (sel.length > 8 ? `\n+${sel.length - 8} more` : "")
      : "none";

    const d = $("desync");
    if (s.desync) {
      d.style.display = "block";
      d.textContent = `DESYNC at tick ${s.desync.tick}\n` + s.desync.lines.join("\n");
    }
  }
}

const fail = (e: unknown): void => {
  $("banner").textContent = "failed to start: " + e;
  console.error(e);
};

const replayName = params.get("replay");
if (replayName) {
  fetch("/replays/" + encodeURIComponent(replayName))
    .then((r) => {
      if (!r.ok) throw new Error(`replay not found (${r.status})`);
      return r.arrayBuffer();
    })
    .then((b) => runReplay(new Uint8Array(b), replayName))
    .catch(fail);
} else if (!params.get("room")) {
  document.body.classList.add("lobby");
  const stopLobby = runLobby($("lobby"), (data, name) => {
    stopLobby();
    runReplay(data, name).catch(fail);
  });
} else boot().catch(fail);
