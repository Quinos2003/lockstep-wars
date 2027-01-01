// Shapes produced by internal/adapters/inbound/wasmjs/view.go.

export interface EntityView {
  id: number;
  owner: number; // -1 for neutral ore
  kind: "hub" | "foundry" | "ore" | "drone" | "warden" | "spark";
  x: number; // raw Q16.16
  y: number;
  hp: number;
  maxHp: number;
  size: number;
  ox: number;
  oy: number;
  order: string;
  progress: number;
  buildTicks: number;
  queue: number;
  queuePct: number;
  carry: number;
  amount: number;
}

export interface PlayerView {
  name: string;
  ore: number;
  alive: boolean;
}

export interface StateView {
  phase: "connecting" | "lobby" | "playing" | "failed" | "replay";
  slot: number; // -1 spectator
  token: string;
  tick: number;
  pending: number;
  hash: string;
  players: PlayerView[] | null;
  entities: EntityView[] | null;
  winner: number;
  desync?: { tick: number; lines: string[] };
  error?: string;
  roomSize: number;
  delay: number; // input delay in ticks, adapted by the relay
  viewAs: number; // whose fog is shown; -1 = everything
  replay?: { length: number };
}

export interface MapView {
  w: number;
  h: number;
  terrain: number[];
}

export interface CommandJSON {
  kind: "move" | "attack" | "gather" | "build" | "train" | "stop";
  units: number[];
  target?: number;
  x?: number;
  y?: number;
  build?: "foundry" | "drone" | "warden" | "spark";
}

export interface LSW {
  // join, onFrame, issue: "" on success, else error text (bad arguments
  // included; the bridge never throws).
  join(room: string, name: string, players: number, token: string, spectate: boolean, desyncAt: number): string;
  onFrame(frame: Uint8Array): string;
  takeOutbox(): Uint8Array<ArrayBuffer>[];
  // advance runs at most 50 ticks per call (the bridge clamps it), so a long
  // catch-up is spread over many calls.
  advance(max: number): number;
  issue(cmd: CommandJSON): string;
  state(): string;
  map(): string | null;
  fog(): Uint8Array | null;
  pending(): number;
  viewAs(player: number): string; // "" or error text
  loadReplay(data: Uint8Array): string; // "" or error text
  replayStep(n: number): number; // ticks run, at most 50
  replaySeek(tick: number): number; // ticks still to go; call again until 0
}

declare global {
  interface Window {
    lsw: LSW;
    lswReady?: () => void;
    Go: new () => { importObject: WebAssembly.Imports; run(inst: WebAssembly.Instance): Promise<void> };
  }
}

export const FIX = 65536;
