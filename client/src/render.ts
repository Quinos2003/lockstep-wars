import { Camera } from "./camera";
import { EntityView, FIX, MapView, StateView } from "./types";

export const TILE = 14;
export const COLORS = ["#4aa3ff", "#ff6b5b", "#6fd36f", "#ffcf4a", "#c77dff", "#4ae0d0"];
const ORE = "#7fe7ff";

export interface Ghost {
  tx: number;
  ty: number;
  size: number;
}

// Renderer draws the state with simple shapes and interpolates unit
// positions between the last two ticks.
export class Renderer {
  private terrain: HTMLCanvasElement | null = null;
  private prev = new Map<number, [number, number]>();
  private cur = new Map<number, [number, number]>();
  private lastTick = -1;
  private tickAt = 0;

  constructor(private ctx: CanvasRenderingContext2D) {}

  setMap(m: MapView): void {
    const c = document.createElement("canvas");
    c.width = m.w * TILE;
    c.height = m.h * TILE;
    const g = c.getContext("2d")!;
    for (let y = 0; y < m.h; y++) {
      for (let x = 0; x < m.w; x++) {
        const rock = m.terrain[y * m.w + x] === 1;
        g.fillStyle = rock ? "#454c55" : (x + y) % 2 ? "#20262d" : "#222930";
        g.fillRect(x * TILE, y * TILE, TILE, TILE);
        if (rock) {
          g.fillStyle = "#565e68";
          g.fillRect(x * TILE + 3, y * TILE + 3, TILE - 6, TILE - 6);
        }
      }
    }
    this.terrain = c;
  }

  // pos returns the interpolated pixel position of an entity.
  private pos(e: EntityView, alpha: number): [number, number] {
    const c: [number, number] = [(e.x / FIX) * TILE, (e.y / FIX) * TILE];
    const p = this.prev.get(e.id);
    if (!p) return c;
    return [p[0] + (c[0] - p[0]) * alpha, p[1] + (c[1] - p[1]) * alpha];
  }

  draw(
    s: StateView,
    fog: Uint8Array | null,
    mapW: number,
    selected: Set<number>,
    ghost: Ghost | null,
    box: [number, number, number, number] | null,
    cam: Camera,
  ): void {
    const ctx = this.ctx;
    const now = performance.now();
    const ents = s.entities ?? [];
    if (s.tick !== this.lastTick) {
      this.prev = this.cur;
      this.cur = new Map(ents.map((e) => [e.id, [(e.x / FIX) * TILE, (e.y / FIX) * TILE]]));
      this.lastTick = s.tick;
      this.tickAt = now;
    }
    const alpha = Math.min(1, (now - this.tickAt) / 100);

    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.clearRect(0, 0, ctx.canvas.width, ctx.canvas.height);
    // world space: everything below is drawn in world pixels
    ctx.setTransform(cam.zoom, 0, 0, cam.zoom, -cam.x * cam.zoom, -cam.y * cam.zoom);
    if (this.terrain) ctx.drawImage(this.terrain, 0, 0);

    // buildings and ore first, units on top
    const sorted = [...ents].sort((a, b) => Number(a.size === 0) - Number(b.size === 0) || a.id - b.id);
    for (const e of sorted) this.drawEntity(e, alpha, selected.has(e.id));

    if (fog) this.drawFog(fog, mapW);

    if (ghost) {
      ctx.strokeStyle = "#ffffff";
      ctx.setLineDash([4, 3]);
      ctx.strokeRect(ghost.tx * TILE, ghost.ty * TILE, ghost.size * TILE, ghost.size * TILE);
      ctx.setLineDash([]);
    }
    ctx.setTransform(1, 0, 0, 1, 0, 0); // screen space
    if (box) {
      ctx.strokeStyle = "#9fe";
      ctx.strokeRect(box[0], box[1], box[2] - box[0], box[3] - box[1]);
    }
  }

  private drawFog(fog: Uint8Array, w: number): void {
    const ctx = this.ctx;
    for (let i = 0; i < fog.length; i++) {
      const v = fog[i];
      if (v === 2) continue;
      ctx.fillStyle = v === 0 ? "#0b0d10" : "rgba(8,10,13,0.55)";
      // +0.5 overlap hides seams between tiles when zoomed
      ctx.fillRect((i % w) * TILE, Math.floor(i / w) * TILE, TILE + 0.5, TILE + 0.5);
    }
  }

  private drawEntity(e: EntityView, alpha: number, sel: boolean): void {
    const ctx = this.ctx;
    const color = e.owner < 0 ? ORE : COLORS[e.owner % COLORS.length];
    const [x, y] = this.pos(e, alpha);
    const building = e.kind === "hub" || e.kind === "foundry" || e.kind === "ore";
    const building_done = !building || e.kind === "ore" || e.kind === "hub" || e.progress >= e.buildTicks;
    ctx.globalAlpha = building_done ? 1 : 0.5;
    ctx.fillStyle = color;
    ctx.strokeStyle = "#0b0d10";
    ctx.lineWidth = 1.5;

    if (building) {
      const px = e.ox * TILE;
      const py = e.oy * TILE;
      const sz = e.size * TILE;
      if (e.kind === "ore") {
        this.hexagon(x, y, TILE * 0.45);
        ctx.globalAlpha = 0.35 + 0.65 * Math.min(1, e.amount / 1500);
        ctx.fill();
        ctx.globalAlpha = 1;
        ctx.stroke();
      } else {
        ctx.fillRect(px + 2, py + 2, sz - 4, sz - 4);
        ctx.strokeRect(px + 2, py + 2, sz - 4, sz - 4);
        if (e.kind === "foundry") {
          ctx.fillStyle = "#0b0d10";
          ctx.fillRect(px + sz / 2 - 4, py + 2, 8, 8);
        } else {
          ctx.fillStyle = "rgba(255,255,255,0.25)";
          ctx.fillRect(px + sz / 2 - 6, py + sz / 2 - 6, 12, 12);
        }
      }
      ctx.globalAlpha = 1;
      if (!building_done) this.bar(px, py + sz - 4, sz, e.progress / e.buildTicks, "#ddd");
      if (e.queue > 0) this.bar(px, py + sz, sz, e.queuePct / 100, "#9fe");
      if (sel) {
        ctx.strokeStyle = "#fff";
        ctx.strokeRect(px, py, sz, sz);
      }
      if (e.kind !== "ore" && (sel || e.hp < e.maxHp)) this.bar(px, py - 4, sz, e.hp / e.maxHp, "#5d5");
      return;
    }

    ctx.globalAlpha = 1;
    ctx.beginPath();
    if (e.kind === "drone") {
      ctx.arc(x, y, 4, 0, Math.PI * 2);
    } else if (e.kind === "warden") {
      ctx.moveTo(x, y - 6);
      ctx.lineTo(x + 6, y + 5);
      ctx.lineTo(x - 6, y + 5);
      ctx.closePath();
    } else {
      ctx.moveTo(x, y - 6);
      ctx.lineTo(x + 5, y);
      ctx.lineTo(x, y + 6);
      ctx.lineTo(x - 5, y);
      ctx.closePath();
    }
    ctx.fill();
    ctx.stroke();
    if (e.carry > 0) {
      ctx.fillStyle = ORE;
      ctx.fillRect(x + 3, y - 6, 3, 3);
    }
    if (sel) {
      ctx.strokeStyle = "#fff";
      ctx.beginPath();
      ctx.arc(x, y, 8, 0, Math.PI * 2);
      ctx.stroke();
    }
    if (sel || e.hp < e.maxHp) this.bar(x - 7, y - 11, 14, e.hp / e.maxHp, "#5d5");
  }

  private hexagon(x: number, y: number, r: number): void {
    const ctx = this.ctx;
    ctx.beginPath();
    for (let i = 0; i < 6; i++) {
      const a = (Math.PI / 3) * i + Math.PI / 6;
      const px = x + r * Math.cos(a);
      const py = y + r * Math.sin(a);
      if (i === 0) ctx.moveTo(px, py);
      else ctx.lineTo(px, py);
    }
    ctx.closePath();
  }

  private bar(x: number, y: number, w: number, frac: number, color: string): void {
    const ctx = this.ctx;
    ctx.fillStyle = "#000";
    ctx.fillRect(x, y, w, 3);
    ctx.fillStyle = color;
    ctx.fillRect(x, y, Math.max(0, Math.min(1, frac)) * w, 3);
  }
}
