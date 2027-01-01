// In-browser replay viewer: the replay's input log runs through the same
// Go sim in WASM. Play, pause, speed, seek (keyframed in Go, so seeking
// backwards is cheap) and any player's perspective.
import { Camera } from "./camera";
import { attachCameraControls, Minimap } from "./minimap";
import { COLORS, Renderer, TILE } from "./render";
import { MapView, StateView } from "./types";
import { loadWasm } from "./wasm";

const $ = (id: string) => document.getElementById(id)!;

export async function runReplay(data: Uint8Array, label: string): Promise<void> {
  document.body.classList.remove("lobby");
  document.body.classList.add("replay");
  await loadWasm();
  const err = window.lsw.loadReplay(data);
  if (err) throw new Error("bad replay: " + err);

  const canvas = $("view") as HTMLCanvasElement;
  const renderer = new Renderer(canvas.getContext("2d")!);
  const map = JSON.parse(window.lsw.map()!) as MapView;
  renderer.setMap(map);
  const camera = new Camera(canvas.width, canvas.height, map.w * TILE, map.h * TILE);
  attachCameraControls(canvas, camera);
  const minimap = new Minimap($("minimap") as HTMLCanvasElement, map, camera);

  const play = $("rp-play") as HTMLButtonElement;
  const speed = $("rp-speed") as HTMLSelectElement;
  const seek = $("rp-seek") as HTMLInputElement;
  const pos = $("rp-pos");
  const viewSel = $("viewas") as HTMLSelectElement;
  $("spectator").style.display = "block";

  let playing = true;
  let carry = 0;
  let last = performance.now();
  let dragging = false;
  // A seek is spread over frames: replaySeek simulates a bounded number of
  // ticks per call and returns how many are left.
  let seekTarget: number | null = null;
  const first: StateView = JSON.parse(window.lsw.state());
  const length = first.replay?.length ?? 0;
  seek.max = String(length);

  const all = document.createElement("option");
  all.value = "-1";
  all.textContent = "everyone (no fog)";
  const opts = (first.players ?? []).map((p, i) => {
    const o = document.createElement("option");
    o.value = String(i);
    o.textContent = `${i + 1}: ${p.name}`;
    return o;
  });
  viewSel.replaceChildren(all, ...opts);
  viewSel.onchange = () => void window.lsw.viewAs(Number(viewSel.value));

  play.onclick = () => {
    playing = !playing;
    play.textContent = playing ? "pause" : "play";
  };
  seek.oninput = () => {
    dragging = true;
    seekTarget = Number(seek.value);
  };
  seek.onchange = () => (dragging = false);
  window.addEventListener("keydown", (e) => {
    if (e.key === " ") {
      e.preventDefault();
      play.click();
    } else if (e.key.length === 1 && e.key >= "0" && e.key <= "6") {
      window.lsw.viewAs(Number(e.key) - 1);
      viewSel.value = String(Number(e.key) - 1);
    }
  });

  const fmt = (ticks: number): string => {
    const s = Math.floor(ticks / 10);
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
  };

  const frame = (now: number): void => {
    const dt = Math.min(250, now - last);
    last = now;
    if (seekTarget !== null) {
      if (window.lsw.replaySeek(seekTarget) === 0 && !dragging) seekTarget = null;
    } else if (playing && !dragging) {
      carry += (dt / 100) * Number(speed.value);
      const whole = Math.floor(carry);
      carry -= whole;
      if (whole > 0 && window.lsw.replayStep(whole) === 0) {
        playing = false;
        play.textContent = "play";
      }
    }
    const s: StateView = JSON.parse(window.lsw.state());
    const fog = window.lsw.fog();
    renderer.draw(s, fog, map.w, new Set(), null, null, camera);
    minimap.draw(s, fog);
    if (!dragging && seekTarget === null) seek.value = String(s.tick);
    if (document.activeElement !== viewSel && viewSel.value !== String(s.viewAs)) viewSel.value = String(s.viewAs);
    pos.textContent = `tick ${s.tick} / ${length} · ${fmt(s.tick)} / ${fmt(length)}`;
    let banner = `replay ${label}`;
    if (s.winner >= 0) banner += ` · ${s.players?.[s.winner]?.name ?? "?"} wins`;
    $("banner").textContent = banner;
    $("players").replaceChildren(
      ...(s.players ?? []).map((p, i) => {
        const row = document.createElement("div");
        const sw = document.createElement("span");
        sw.className = "sw";
        sw.style.background = COLORS[i % COLORS.length];
        row.append(sw, `${p.name}${p.alive ? "" : " ✝"} · ore ${p.ore}`);
        return row;
      }),
    );
    requestAnimationFrame(frame);
  };
  requestAnimationFrame(frame);
}
