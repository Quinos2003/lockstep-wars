import { test } from "node:test";
import assert from "node:assert/strict";
import { describeRoom, gameURL, staleNote } from "../src/lobby.ts";

// Room and player names come from users; they must survive the round trip
// through the query string exactly and never inject extra parameters.
test("gameURL encodes names and only sets what was asked", () => {
  const u = new URLSearchParams(gameURL("a&spectate=1 b", { players: 3, name: "x=y&z" }).slice(1));
  assert.equal(u.get("room"), "a&spectate=1 b");
  assert.equal(u.get("name"), "x=y&z");
  assert.equal(u.get("players"), "3");
  assert.equal(u.get("spectate"), null);

  const w = new URLSearchParams(gameURL("r", { spectate: true }).slice(1));
  assert.equal(w.get("spectate"), "1");
  assert.equal(w.get("players"), null);
  assert.equal(w.get("name"), null);
});

// players has one entry per seat; "" marks an open seat.
test("describeRoom counts taken seats and offers Join on an open seat", () => {
  const base = { id: "r", size: 2, started: false, tick: 0, connected: 1, spectators: 0, desynced: false };
  const half = describeRoom({ ...base, players: ["alice", ""] });
  assert.equal(half.status, "waiting 1/2");
  assert.equal(half.who, "alice");
  assert.equal(half.canJoin, true);

  const empty = describeRoom({ ...base, players: ["", ""] });
  assert.deepEqual([empty.status, empty.who, empty.canJoin], ["waiting 0/2", "empty", true]);

  const full = describeRoom({ ...base, players: ["alice", "bob"], spectators: 2 });
  assert.deepEqual([full.status, full.who, full.canJoin], ["waiting 2/2", "alice, bob · 2 watching", false]);

  const live = describeRoom({ ...base, started: true, tick: 40, players: ["alice", ""] });
  assert.deepEqual([live.status, live.canJoin], ["in game, tick 40", false]);

  assert.equal(describeRoom({ ...base, players: null }).status, "waiting 0/2");
});

test("staleNote appears only once the last good list is old", () => {
  assert.equal(staleNote(0, 50_000), "");
  assert.equal(staleNote(40_000, 49_999), "");
  assert.equal(staleNote(40_000, 52_400), "room list not updated for 12 s");
});
