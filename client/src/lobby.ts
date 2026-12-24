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

export function gameURL(room: string, opts: { players?: number; name?: string; spectate?: boolean }): string {
  const q = new URLSearchParams({ room });
  if (opts.players) q.set("players", String(opts.players));
  if (opts.name) q.set("name", opts.name);
  if (opts.spectate) q.set("spectate", "1");
  return "?" + q.toString();
}

export function runLobby(root: HTMLElement): void {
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
  const create = el("button", "Create and join");
  create.onclick = () => {
    localStorage.setItem("lsw-name", name.value);
    location.search = gameURL(room.value.trim() || "demo", { players: Number(players.value), name: name.value });
  };
  form.append(room, name, players, create);

  const list = el("div", undefined, "panel");
  root.append(title, form, list);

  const render = (rooms: RoomInfo[]): void => {
    const rows: HTMLElement[] = [el("h3", `Rooms (${rooms.length})`)];
    if (rooms.length === 0) rows.push(el("div", "no rooms yet: create one"));
    for (const r of rooms) {
      const row = el("div", undefined, "room");
      const who = (r.players ?? []).join(", ") || "empty";
      const status = r.started ? `in game, tick ${r.tick}` : `waiting ${(r.players ?? []).length}/${r.size}`;
      row.append(el("b", r.id), el("span", ` · ${status} · ${who}` + (r.spectators ? ` · ${r.spectators} watching` : "")));
      if (!r.started && (r.players ?? []).length < r.size) {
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

  const refresh = async (): Promise<void> => {
    try {
      const res = await fetch("/api/rooms");
      render((await res.json()) as RoomInfo[]);
    } catch {
      list.replaceChildren(el("h3", "Rooms"), el("div", "relay unreachable"));
    }
  };
  void refresh();
  setInterval(() => void refresh(), 2000);
}
