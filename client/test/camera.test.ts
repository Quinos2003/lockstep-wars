import { test } from "node:test";
import assert from "node:assert/strict";
import { Camera, wheelFactor } from "../src/camera.ts";

const near = (a: number, b: number) => assert.ok(Math.abs(a - b) < 1e-9, `${a} != ${b}`);

test("zoom keeps the point under the cursor fixed", () => {
  const c = new Camera(600, 600, 600, 600);
  const before = c.toWorld(150, 450);
  c.zoomAt(150, 450, 2);
  const after = c.toWorld(150, 450);
  near(before[0], after[0]);
  near(before[1], after[1]);
  assert.equal(c.zoom, 2);
});

test("zoom and position are clamped to the world", () => {
  const c = new Camera(600, 600, 600, 600);
  c.zoomAt(0, 0, 10);
  assert.equal(c.zoom, 3);
  c.pan(-10000, -10000);
  assert.deepEqual([c.x, c.y], [0, 0]);
  c.pan(10000, 10000);
  near(c.x, 600 - 200);
  near(c.y, 600 - 200);
  c.zoomAt(0, 0, 0.01);
  assert.deepEqual([c.zoom, c.x, c.y], [1, 0, 0]);
});

test("screen and world conversions are inverse", () => {
  const c = new Camera(600, 600, 600, 600);
  c.zoomAt(300, 300, 2.5);
  c.centerOn(100, 500);
  const [sx, sy] = c.toScreen(123, 456);
  const [wx, wy] = c.toWorld(sx, sy);
  near(wx, 123);
  near(wy, 456);
  const [vx, vy, vw, vh] = c.visible();
  assert.ok(vx >= 0 && vy >= 0 && vx + vw <= 600 + 1e-9 && vy + vh <= 600 + 1e-9);
});

test("wheel zoom is proportional to the delta and capped per event", () => {
  near(wheelFactor(0), 1);
  const notch = wheelFactor(-100);
  assert.ok(notch > 1.15 && notch < 1.2, `notch ${notch}`);
  near(wheelFactor(100), 1 / notch);
  const swipe = wheelFactor(-4); // a trackpad event
  assert.ok(swipe > 1 && swipe < 1.01, `trackpad ${swipe}`);
  near(wheelFactor(-100000), 1.25);
  near(wheelFactor(100000), 1 / 1.25);
  near(wheelFactor(-3, 1), wheelFactor(-48)); // lines
  near(wheelFactor(-1, 2), 1.25); // a page is capped
});
