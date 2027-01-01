// Lobby: lists rooms from /api/rooms and lets the player create, join or
// watch one. Everything from the server is rendered with textContent.

export interface RoomInfo {
  id: string;
  size: number;
  started: boolean;
  tick: number;
  connected: number;
  players: string[] | null;
  spectators: number;
  desynced: boolean;
}

function el<K extends keyof HTMLElementTagNameMap>(tag: K, text?: string, cls?: string): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  if (text !== undefined) e.textContent = text;
  if (cls) e.className = cls;
  return e;
}

// describeRoom summarises one room for its lobby row. players has one
// entry per seat, "" for a seat nobody has taken yet.
export function describeRoom(r: RoomInfo): { status: string; who: string; canJoin: boolean } {
  const taken = (r.players ?? []).filter((p) => p !== "");
  const status = r.started ? `in game, tick ${r.tick}` : `waiting ${taken.length}/${r.size}`;
  let who = taken.join(", ") || "empty";
  if (r.spectators) who += ` · ${r.spectators} watching`;
  return { status, who, canJoin: !r.started && taken.length < r.size };
}

// staleNote says how old the shown list is once it is older than
// staleAfterMs, else "".
export function staleNote(lastGoodMs: number, nowMs: number, staleAfterMs = 10_000): string {
  if (lastGoodMs === 0 || nowMs - lastGoodMs < staleAfterMs) return "";
  return `room list not updated for ${Math.round((nowMs - lastGoodMs) / 1000)} s`;
}

export function gameURL(room: string, opts: { players?: number; name?: string; spectate?: boolean }): string {
  const q = new URLSearchParams({ room });
  if (opts.players) q.set("players", String(opts.players));
  if (opts.name) q.set("name", opts.name);
  if (opts.spectate) q.set("spectate", "1");
  return "?" + q.toString();
}

export interface ReplayEntry {
  name: string;
  size: number;
  modified: string;
}

// runLobby shows the lobby and returns a function that stops its polling.
export function runLobby(root: HTMLElement, openReplay: (data: Uint8Array, name: string) => void): () => void {
  root.replaceChildren();
  const title = el("h2", "Lockstep Wars");
  const form = el("div", undefined, "panel");
  form.append(el("h3", "New room"));
  const room = el("input");
  room.placeholder = "room name";
  room.value = "room-" + Math.floor(Math.random() * 10000);
  room.maxLength = 32;
  const name = el("input");
  name.placeholder = "your name";
  name.value = localStorage.getItem("lsw-name") || "";
  name.maxLength = 32;
  const players = el("select");
  for (let n = 2; n <= 6; n++) {
    const o = el("option", `${n} players`);
    o.value = String(n);
    players.append(o);
  }
  const create = el("button", "Join or create");
  create.onclick = () => {
    localStorage.setItem("lsw-name", name.value);
    location.search = gameURL(room.value.trim() || "demo", { players: Number(players.value), name: name.value });
  };
  form.append(room, name, players, create);

  const list = el("div", undefined, "panel");
  const replays = el("div", undefined, "panel");
  const file = el("input");
  file.type = "file";
  file.accept = ".lswr";
  file.onchange = async () => {
    const f = file.files?.[0];
    if (f) openReplay(new Uint8Array(await f.arrayBuffer()), f.name);
  };
  const replayList = el("div");
  replays.append(el("h3", "Replays"), replayList, el("div", "or open a replay file: "), file);
  root.append(title, form, list, replays);

  const loadReplays = async (): Promise<void> => {
    try {
      const res = await fetch("/api/replays");
      if (res.status === 404) {
        replayList.replaceChildren(el("div", "this relay does not publish replays"));
        return;
      }
      if (!res.ok) throw new Error(String(res.status));
      const items = (await res.json()) as ReplayEntry[];
      if (!Array.isArray(items) || items.length === 0) {
        replayList.replaceChildren(el("div", "no replays yet (saved when a room closes)"));
        return;
      }
      replayList.replaceChildren(
        ...items.slice(0, 20).map((r) => {
          const row = el("div", undefined, "room");
          const a = el("a", r.name);
          a.href = "?" + new URLSearchParams({ replay: r.name }).toString();
          row.append(a, el("span", ` · ${(r.size / 1024).toFixed(1)} KB · ${new Date(r.modified).toLocaleString()}`));
          return row;
        }),
      );
    } catch {
      replayList.replaceChildren(el("div", "replays unavailable"));
    }
  };
  void loadReplays();

  const render = (rooms: RoomInfo[]): void => {
    const rows: HTMLElement[] = [el("h3", `Rooms (${rooms.length})`)];
    if (rooms.length === 0) rows.push(el("div", "no rooms yet: create one"));
    for (const r of rooms) {
      const row = el("div", undefined, "room");
      const d = describeRoom(r);
      row.append(el("b", r.id), el("span", ` · ${d.status} · ${d.who}`));
      if (d.canJoin) {
        const join = el("button", "Join");
        join.onclick = () => {
          localStorage.setItem("lsw-name", name.value);
          location.search = gameURL(r.id, { players: r.size, name: name.value });
        };
        row.append(join);
      }
      const watch = el("button", "Watch");
      watch.onclick = () => (location.search = gameURL(r.id, { spectate: true }));
      row.append(watch);
      rows.push(row);
    }
    list.replaceChildren(...rows);
  };

  // The room list is opt-in on the relay (-rooms-api): a 404 means "no
  // list here". Polls are skipped while the tab is hidden and jittered so
  // many tabs do not arrive together; if polls keep failing the last list
  // stays up with a note saying how old it is.
  const message = (text: string): void => list.replaceChildren(el("h3", "Rooms"), el("div", text));
  let lastGood = 0;
  const failed = (text: string): void => {
    const note = staleNote(lastGood, Date.now());
    if (lastGood === 0) {
      message(text);
      return;
    }
    list.querySelector(".stale")?.remove();
    if (note) list.append(el("div", note, "stale"));
  };
  const refresh = async (): Promise<void> => {
    let res: Response;
    try {
      res = await fetch("/api/rooms");
    } catch {
      failed("relay unreachable");
      return;
    }
    if (res.status === 404) {
      message("this relay does not publish its room list: enter a room name above to join or create it");
      return;
    }
    try {
      if (!res.ok) throw new Error(String(res.status));
      const rooms = (await res.json()) as RoomInfo[];
      render(Array.isArray(rooms) ? rooms : []);
      lastGood = Date.now();
    } catch {
      failed("could not read the room list");
    }
  };
  let stopped = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const loop = (): void => {
    if (stopped) return;
    const next = (): void => {
      if (!stopped) timer = setTimeout(loop, 2000 + Math.random() * 1000);
    };
    if (document.hidden) return next();
    void refresh().finally(next);
  };
  const onVisible = (): void => {
    if (!document.hidden && !stopped) void refresh();
  };
  document.addEventListener("visibilitychange", onVisible);
  loop();
  return () => {
    stopped = true;
    clearTimeout(timer);
    document.removeEventListener("visibilitychange", onVisible);
  };
}
