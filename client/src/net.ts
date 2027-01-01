// WebSocket transport. Frames are opaque bytes shuttled between the relay
// and the Go session running in WASM; nothing here understands them.

export interface JoinParams {
  room: string;
  name: string;
  players: number;
  spectate: boolean;
  desyncAt: number;
}

export class Net {
  private ws: WebSocket | null = null;
  private retry = 0;
  status = "connecting";
  onStatus: () => void = () => {};

  constructor(private params: JoinParams) {}

  private tokenKey(): string {
    return `lsw-token-${this.params.room}`;
  }

  connect(): void {
    const proto = location.protocol === "https:" ? "wss" : "ws";
    const ws = new WebSocket(`${proto}://${location.host}/ws`);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    ws.onopen = () => {
      this.retry = 0;
      this.status = "connected";
      this.onStatus();
      const token = sessionStorage.getItem(this.tokenKey()) ?? "";
      const p = this.params;
      // A fresh session each connection: on reconnect the relay replies with
      // Start + Catchup and the session fast-forwards from tick 0.
      const err = window.lsw.join(p.room, p.name, p.players, token, p.spectate, p.desyncAt);
      if (err) {
        this.status = "join rejected: " + err;
        this.onStatus();
        return;
      }
      this.flush();
    };
    ws.onmessage = (ev: MessageEvent<ArrayBuffer>) => {
      const err = window.lsw.onFrame(new Uint8Array(ev.data));
      if (err) console.warn("frame rejected:", err);
    };
    ws.onclose = () => {
      this.status = "disconnected, retrying";
      this.onStatus();
      this.ws = null;
      const wait = Math.min(5000, 500 * 2 ** this.retry++);
      setTimeout(() => this.connect(), wait);
    };
  }

  saveToken(token: string): void {
    if (token) sessionStorage.setItem(this.tokenKey(), token);
  }

  flush(): void {
    const frames = window.lsw.takeOutbox();
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return;
    for (const f of frames) this.ws.send(f);
  }
}
