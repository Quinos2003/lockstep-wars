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
  private stopped = false;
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
        this.stopped = true;
        this.status = "join rejected: " + err;
        this.onStatus();
        ws.close();
        return;
      }
      this.flush();
    };
    ws.onmessage = (ev: MessageEvent<ArrayBuffer>) => {
      const err = window.lsw.onFrame(new Uint8Array(ev.data));
      if (err) console.warn("frame rejected:", err);
    };
    ws.onclose = () => {
      this.ws = null;
      // The relay closes a refused peer after a fatal Error (bad room,
      // server full, expired lobby, restart). Retrying would send the same
      // Hello forever, so retry only when the transport was lost.
      if (this.stopped || JSON.parse(window.lsw.state()).phase === "failed") {
        this.status = "closed";
        this.onStatus();
        return;
      }
      this.status = "disconnected, retrying";
      this.onStatus();
      const wait = Math.min(5000, 500 * 2 ** this.retry++);
      setTimeout(() => this.connect(), wait);
    };
  }

  // connected reports whether frames can be sent now.
  connected(): boolean {
    return this.ws !== null && this.ws.readyState === WebSocket.OPEN;
  }

  saveToken(token: string): void {
    if (token) sessionStorage.setItem(this.tokenKey(), token);
  }

  // flush sends the session's queued frames. While disconnected it leaves
  // them queued (the session caps the queue, dropping hashes first) instead
  // of draining and discarding them; a reconnect starts a fresh session.
  flush(): void {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return;
    for (const f of window.lsw.takeOutbox()) this.ws.send(f);
  }
}
