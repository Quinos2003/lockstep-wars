// Pacer sizes advance calls so catching up stays inside a frame budget.
// WASM shares the page's main thread, and one advance call runs its ticks
// without yielding, so the call size must come from how long a tick takes
// now, not a fixed count: 50 ticks of a busy six-player game can be 200 ms.
export class Pacer {
  // msPerTick is the estimated cost of one tick. It starts high so the
  // first call is a couple of ticks, rises at once when a call was slower
  // (a freeze costs more than a slow catch-up), and falls gradually.
  msPerTick = 4;
  private maxPerCall: number;
  private weight: number;

  // Plain fields, not parameter properties: node runs the tests with type
  // stripping only.
  constructor(maxPerCall = 50, weight = 0.3) {
    this.maxPerCall = maxPerCall;
    this.weight = weight;
  }

  // size is how many ticks to ask for with remainingMs of budget left:
  // at least 1 so progress never stops, at most maxPerCall.
  size(remainingMs: number): number {
    const n = Math.floor(remainingMs / this.msPerTick);
    return Math.max(1, Math.min(this.maxPerCall, n));
  }

  // record folds one call's measured cost into the estimate.
  record(ticks: number, ms: number): void {
    if (ticks <= 0) return;
    const sample = ms / ticks;
    if (sample > this.msPerTick) this.msPerTick = sample;
    else this.msPerTick += this.weight * (sample - this.msPerTick);
  }
}

// runFor calls advance in budget-sized pieces until nothing is left to run
// or budgetMs is spent, and returns the ticks run. now is injectable so
// tests can use a fake clock.
export function runFor(
  pacer: Pacer,
  advance: (max: number) => number,
  budgetMs: number,
  now: () => number = () => performance.now(),
): number {
  const start = now();
  let total = 0;
  for (;;) {
    const left = budgetMs - (now() - start);
    if (left <= 0) break;
    const t0 = now();
    const ran = advance(pacer.size(left));
    pacer.record(ran, now() - t0);
    total += ran;
    if (ran === 0) break;
  }
  return total;
}
