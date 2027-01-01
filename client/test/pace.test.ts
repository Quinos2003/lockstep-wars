import { test } from "node:test";
import assert from "node:assert/strict";
import { Pacer, runFor } from "../src/pace.ts";

// fakeSim charges msPerTick of fake clock per tick run, like a busy game.
function fakeSim(backlog: number, msPerTick: number) {
  let clock = 0;
  const calls: number[] = [];
  const advance = (max: number): number => {
    const n = Math.min(max, backlog, 50);
    backlog -= n;
    clock += n * msPerTick;
    calls.push(n * msPerTick);
    return n;
  };
  return { advance, now: () => clock, calls, left: () => backlog };
}

test("a 200-tick backlog at 3 ms a tick never blocks a frame for long", () => {
  const pacer = new Pacer();
  const sim = fakeSim(200, 3);
  let frames = 0;
  while (sim.left() > 0 && frames < 500) {
    runFor(pacer, sim.advance, 8, sim.now);
    frames++;
  }
  assert.equal(sim.left(), 0, "backlog drained");
  // No single call exceeds the budget plus one tick: the old fixed
  // advance(50) would have been 150 ms.
  const worst = Math.max(...sim.calls);
  assert.ok(worst <= 8 + 3, `a call took ${worst} ms`);
});

test("cheap ticks still drain quickly", () => {
  const pacer = new Pacer();
  const sim = fakeSim(1000, 0.05);
  let frames = 0;
  while (sim.left() > 0) {
    runFor(pacer, sim.advance, 8, sim.now);
    frames++;
  }
  assert.ok(frames <= 10, `took ${frames} frames for 1000 cheap ticks`);
});

test("size is at least one and at most the per-call cap", () => {
  const p = new Pacer(50);
  p.msPerTick = 100;
  assert.equal(p.size(8), 1);
  p.msPerTick = 0.001;
  assert.equal(p.size(8), 50);
});

test("nothing buffered returns at once", () => {
  const pacer = new Pacer();
  const sim = fakeSim(0, 3);
  assert.equal(runFor(pacer, sim.advance, 8, sim.now), 0);
  assert.equal(sim.calls.length, 1);
});

test("a tick that suddenly gets slower shrinks the next call at once", () => {
  const p = new Pacer();
  p.record(10, 1); // 0.1 ms a tick
  p.msPerTick = 0.1;
  p.record(5, 50); // then 10 ms a tick
  assert.equal(p.size(8), 1);
});
