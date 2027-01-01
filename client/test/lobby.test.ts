import { test } from "node:test";
import assert from "node:assert/strict";
import { gameURL } from "../src/lobby.ts";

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
