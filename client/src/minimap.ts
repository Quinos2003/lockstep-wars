// Minimap: the whole map at 3 px per tile with fog, entity dots and the
// camera's viewport. Click or drag on it to move the camera.
import { Camera, wheelFactor } from "./camera";
import { COLORS, TILE } from "./render";
import { FIX, MapView, StateView } from "./types";

export class Minimap {
  private ctx: CanvasRenderingContext2D;
  private scale: number; // minimap pixels per tile
  private terrain: HTMLCanvasElement;
  private map: MapView;
  private camera: Camera;

  constructor(canvas: HTMLCanvasElement, map: MapView, camera: Camera) {
    this.ctx = canvas.getContext("2d")!;
    this.map = map;
    this.camera = camera;
    this.scale = canvas.width / map.w;
    this.terrain = document.createElement("canvas");
    this.terrain.width = canvas.width;
    this.terrain.height = canvas.height;
    const g = this.terrain.getContext("2d")!;
    g.fillStyle = "#20262d";
    g.fillRect(0, 0, canvas.width, canvas.height);
    g.fillStyle = "#565e68";
    for (let i = 0; i < map.terrain.length; i++) {
      if (map.terrain[i] === 1) g.fillRect((i % map.w) * this.scale, Math.floor(i / map.w) * this.scale, this.scale, this.scale);
    }
    let dragging = false;
    const jump = (e: MouseEvent): void => {
      const r = canvas.getBoundingClientRect();
      const tx = (e.clientX - r.left) / this.scale;
      const ty = (e.clientY - r.top) / this.scale;
      camera.centerOn(tx * TILE, ty * TILE);
    };
    canvas.addEventListener("mousedown", (e) => {
      dragging = true;
      jump(e);
    });
    canvas.addEventListener("mousemove", (e) => dragging && jump(e));
    window.addEventListener("mouseup", () => (dragging = false));
  }

  draw(s: StateView, fog: Uint8Array | null): void {
    const ctx = this.ctx;
    const k = this.scale;
    ctx.drawImage(this.terrain, 0, 0);
    for (const e of s.entities ?? []) {
      ctx.fillStyle = e.owner < 0 ? "#7fe7ff" : COLORS[e.owner % COLORS.length];
      if (e.size > 0) ctx.fillRect(e.ox * k, e.oy * k, e.size * k, e.size * k);
      else ctx.fillRect((e.x / FIX) * k - 1, (e.y / FIX) * k - 1, 2, 2);
    }
    if (fog) {
      for (let i = 0; i < fog.length; i++) {
        if (fog[i] === 2) continue;
        ctx.fillStyle = fog[i] === 0 ? "#0b0d10" : "rgba(8,10,13,0.55)";
        ctx.fillRect((i % this.map.w) * k, Math.floor(i / this.map.w) * k, k, k);
      }
    }
    const [vx, vy, vw, vh] = this.camera.visible();
    ctx.strokeStyle = "#ffffff";
    ctx.lineWidth = 1;
    ctx.strokeRect((vx / TILE) * k + 0.5, (vy / TILE) * k + 0.5, (vw / TILE) * k - 1, (vh / TILE) * k - 1);
  }
}

// attachCameraControls adds wheel zoom on the main view and arrow-key pan.
export function attachCameraControls(canvas: HTMLCanvasElement, camera: Camera): void {
  canvas.addEventListener(
    "wheel",
    (e) => {
      e.preventDefault();
      const r = canvas.getBoundingClientRect();
      camera.zoomAt(e.clientX - r.left, e.clientY - r.top, wheelFactor(e.deltaY, e.deltaMode));
    },
    { passive: false },
  );
  window.addEventListener("keydown", (e) => {
    // Leave arrows to focused controls (seek slider, view-as select, inputs).
    const t = e.target;
    if (t instanceof HTMLInputElement || t instanceof HTMLSelectElement || t instanceof HTMLTextAreaElement) return;
    const step = 60;
    if (e.key === "ArrowLeft") camera.pan(-step, 0);
    else if (e.key === "ArrowRight") camera.pan(step, 0);
    else if (e.key === "ArrowUp") camera.pan(0, -step);
    else if (e.key === "ArrowDown") camera.pan(0, step);
    else return;
    e.preventDefault();
  });
}
