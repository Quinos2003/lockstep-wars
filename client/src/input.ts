import { TILE } from "./render";
import { CommandJSON, EntityView, FIX, StateView } from "./types";

// Input turns mouse and keyboard into commands for the local player's
// units. Commands go to the Go session, which schedules them input-delay
// ticks ahead and sends them to the relay.
export class Input {
  selected = new Set<number>();
  buildMode = false;
  dragStart: [number, number] | null = null;
  dragNow: [number, number] | null = null;
  mouseTile: [number, number] = [0, 0];
  private state: StateView | null = null;

  constructor(private canvas: HTMLCanvasElement, private issue: (c: CommandJSON) => void) {
    canvas.addEventListener("mousedown", (e) => this.down(e));
    canvas.addEventListener("mousemove", (e) => this.move(e));
    window.addEventListener("mouseup", (e) => this.up(e));
    canvas.addEventListener("contextmenu", (e) => {
      e.preventDefault();
      this.right(e);
    });
    window.addEventListener("keydown", (e) => this.key(e));
  }

  update(s: StateView): void {
    this.state = s;
    const alive = new Set((s.entities ?? []).filter((e) => e.owner === s.slot).map((e) => e.id));
    for (const id of [...this.selected]) if (!alive.has(id)) this.selected.delete(id);
  }

  box(): [number, number, number, number] | null {
    if (!this.dragStart || !this.dragNow) return null;
    const [ax, ay] = this.dragStart;
    const [bx, by] = this.dragNow;
    if (Math.abs(ax - bx) < 4 && Math.abs(ay - by) < 4) return null;
    return [Math.min(ax, bx), Math.min(ay, by), Math.max(ax, bx), Math.max(ay, by)];
  }

  private point(e: MouseEvent): [number, number] {
    const r = this.canvas.getBoundingClientRect();
    return [e.clientX - r.left, e.clientY - r.top];
  }

  private mine(): EntityView[] {
    const s = this.state;
    if (!s || s.slot < 0) return [];
    return (s.entities ?? []).filter((e) => e.owner === s.slot);
  }

  private selectedEntities(): EntityView[] {
    return this.mine().filter((e) => this.selected.has(e.id));
  }

  // hit returns the entity under a canvas point, preferring units.
  private hit(px: number, py: number): EntityView | null {
    const ents = this.state?.entities ?? [];
    const tx = px / TILE;
    const ty = py / TILE;
    let best: EntityView | null = null;
    let bestD = 0.7 * 0.7;
    for (const e of ents) {
      if (e.size > 0) continue;
      const dx = e.x / FIX - tx;
      const dy = e.y / FIX - ty;
      const d = dx * dx + dy * dy;
      if (d < bestD) {
        best = e;
        bestD = d;
      }
    }
    if (best) return best;
    for (const e of ents) {
      if (e.size > 0 && tx >= e.ox && tx < e.ox + e.size && ty >= e.oy && ty < e.oy + e.size) return e;
    }
    return null;
  }

  private down(e: MouseEvent): void {
    if (e.button !== 0) return;
    const p = this.point(e);
    if (this.buildMode) {
      const drone = this.selectedEntities().find((u) => u.kind === "drone");
      if (drone) {
        this.issue({ kind: "build", units: [drone.id], build: "foundry", x: this.mouseTile[0], y: this.mouseTile[1] });
      }
      this.buildMode = false;
      return;
    }
    this.dragStart = p;
    this.dragNow = p;
  }

  private move(e: MouseEvent): void {
    const p = this.point(e);
    this.mouseTile = [Math.floor(p[0] / TILE), Math.floor(p[1] / TILE)];
    if (this.dragStart) this.dragNow = p;
  }

  private up(e: MouseEvent): void {
    if (e.button !== 0 || !this.dragStart) return;
    const box = this.box();
    const start = this.dragStart;
    this.dragStart = this.dragNow = null;
    if (!e.shiftKey) this.selected.clear();
    if (box) {
      for (const u of this.mine()) {
        if (u.size > 0) continue;
        const x = (u.x / FIX) * TILE;
        const y = (u.y / FIX) * TILE;
        if (x >= box[0] && x <= box[2] && y >= box[1] && y <= box[3]) this.selected.add(u.id);
      }
      return;
    }
    const h = this.hit(start[0], start[1]);
    if (h && h.owner === this.state?.slot) this.selected.add(h.id);
  }

  private right(e: MouseEvent): void {
    const units = this.selectedEntities().filter((u) => u.size === 0);
    if (units.length === 0) return;
    const ids = units.map((u) => u.id);
    const [px, py] = this.point(e);
    const target = this.hit(px, py);
    const s = this.state!;
    if (target && target.kind === "ore") {
      const drones = units.filter((u) => u.kind === "drone").map((u) => u.id);
      if (drones.length) this.issue({ kind: "gather", units: drones, target: target.id });
      const others = units.filter((u) => u.kind !== "drone").map((u) => u.id);
      if (others.length) this.issue({ kind: "move", units: others, x: Math.floor(px / TILE), y: Math.floor(py / TILE) });
      return;
    }
    if (target && target.owner >= 0 && target.owner !== s.slot) {
      this.issue({ kind: "attack", units: ids, target: target.id });
      return;
    }
    this.issue({ kind: "move", units: ids, x: Math.floor(px / TILE), y: Math.floor(py / TILE) });
  }

  private train(kind: "hub" | "foundry", unit: "drone" | "warden" | "spark"): void {
    const b = this.selectedEntities().find((x) => x.kind === kind);
    if (b) this.issue({ kind: "train", units: [b.id], build: unit });
  }

  private key(e: KeyboardEvent): void {
    switch (e.key.toLowerCase()) {
      case "q":
        this.train("hub", "drone");
        break;
      case "w":
        this.train("foundry", "warden");
        break;
      case "e":
        this.train("foundry", "spark");
        break;
      case "s": {
        const ids = this.selectedEntities().filter((u) => u.size === 0).map((u) => u.id);
        if (ids.length) this.issue({ kind: "stop", units: ids });
        break;
      }
      case "b":
        this.buildMode = this.selectedEntities().some((u) => u.kind === "drone");
        break;
      case "escape":
        this.buildMode = false;
        this.selected.clear();
        break;
    }
  }
}
