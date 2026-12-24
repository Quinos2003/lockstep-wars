import { Input } from "./input";
import { Net } from "./net";
import { COLORS, Renderer } from "./render";
import { CommandJSON, MapView, StateView } from "./types";

const params = new URLSearchParams(location.search);
const join = {
  room: params.get("room") || "demo",
  name: params.get("name") || "player-" + Math.floor(Math.random() * 1000),
  players: Math.max(2, Math.min(6, Number(params.get("players") || 2))),
  spectate: params.get("spectate") === "1",
  desyncAt: Number(params.get("desync") || 0),
};

const $ = (id: string) => document.getElementById(id)!;

async function boot(): Promise<void> {
  const go = new window.Go();
  const ready = new Promise<void>((resolve) => (window.lswReady = resolve));
  const result = await WebAssembly.instantiateStreaming(fetch("sim.wasm"), go.importObject);
  void go.run(result.instance);
  await ready;

  const canvas = $("view") as HTMLCanvasElement;
  const renderer = new Renderer(canvas.getContext("2d")!);
  const net = new Net(join);
  const input = new Input(canvas, (c: CommandJSON) => {
    const err = window.lsw.issue(JSON.stringify(c));
    if (err) console.warn("command rejected:", err);
    net.flush();
  });
  net.onStatus = () => ($("net").dataset.status = net.status);
  net.connect();

  let map: MapView | null = null;
  let lastHud = 0;
  let tickTimes: number[] = [];

  const step = (budget: number): void => {
    const ran = window.lsw.advance(budget);
    if (ran > 0) {
      const now = performance.now();
      for (let i = 0; i < Math.min(ran, 20); i++) tickTimes.push(now);
      tickTimes = tickTimes.filter((t) => now - t < 2000);
    }
    net.flush();
  };

  // Background tabs get no animation frames; keep executing ticks so the
  // hash reports keep flowing and the client never falls far behind.
  setInterval(() => {
    if (document.hidden) step(100000);
  }, 500);

  const frame = (): void => {
    // Run every buffered tick. A big backlog (reconnect / late join) is
    // fast-forwarded in chunks so the page stays responsive.
    step(window.lsw.pending() > 50 ? 3000 : 50);
    const s: StateView = JSON.parse(window.lsw.state());
    if (s.token) net.saveToken(s.token);
    if (!map && s.phase === "playing") {
      const m = window.lsw.map();
      if (m) {
        map = JSON.parse(m) as MapView;
        renderer.setMap(map);
      }
    }
    input.update(s);
    const fog = s.phase === "playing" ? window.lsw.fog() : null;
    const ghost = input.buildMode ? { tx: input.mouseTile[0], ty: input.mouseTile[1], size: 2 } : null;
    if (map) renderer.draw(s, fog, map.w, input.selected, ghost, input.box());
    const now = performance.now();
    if (now - lastHud > 200) {
      lastHud = now;
      hud(s, net.status, tickTimes.length / 2);
    }
    requestAnimationFrame(frame);
  };
  requestAnimationFrame(frame);

  function hud(s: StateView, status: string, tps: number): void {
    const me = s.slot >= 0 ? `slot ${s.slot}` : "spectator";
    let banner = `room ${join.room} · ${me}`;
    if (s.phase === "lobby") banner = `waiting for players (${s.roomSize} needed)…`;
    if (s.phase === "connecting") banner = "connecting…";
    if (s.error) banner = "error: " + s.error;
    if (s.winner >= 0) banner = s.winner === s.slot ? "victory" : `${s.players?.[s.winner]?.name ?? "?"} wins`;
    else if (s.slot >= 0 && s.players && !s.players[s.slot]?.alive) banner = "defeated";
    if (input.buildMode) banner += " · placing Foundry (150 ore)";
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

boot().catch((e) => {
  $("banner").textContent = "failed to start: " + e;
  console.error(e);
});
