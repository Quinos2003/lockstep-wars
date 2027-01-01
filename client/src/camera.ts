// Camera over the map: zoom around a point, pan, and convert between
// screen and world pixels. World pixels are tile coordinates times TILE.

export class Camera {
  zoom = 1;
  x = 0; // world pixel at the left edge of the view
  y = 0;

  viewW: number;
  viewH: number;
  worldW: number;
  worldH: number;
  minZoom: number;
  maxZoom: number;

  // Plain fields (no parameter properties) so Node can run the tests with
  // type stripping alone.
  constructor(viewW: number, viewH: number, worldW: number, worldH: number, minZoom = 1, maxZoom = 3) {
    this.viewW = viewW;
    this.viewH = viewH;
    this.worldW = worldW;
    this.worldH = worldH;
    this.minZoom = minZoom;
    this.maxZoom = maxZoom;
  }

  // Keep the view inside the world (or centred when the world is smaller).
  clamp(): void {
    this.zoom = Math.min(this.maxZoom, Math.max(this.minZoom, this.zoom));
    const vw = this.viewW / this.zoom;
    const vh = this.viewH / this.zoom;
    this.x = vw >= this.worldW ? (this.worldW - vw) / 2 : Math.min(this.worldW - vw, Math.max(0, this.x));
    this.y = vh >= this.worldH ? (this.worldH - vh) / 2 : Math.min(this.worldH - vh, Math.max(0, this.y));
  }

  toWorld(sx: number, sy: number): [number, number] {
    return [this.x + sx / this.zoom, this.y + sy / this.zoom];
  }

  toScreen(wx: number, wy: number): [number, number] {
    return [(wx - this.x) * this.zoom, (wy - this.y) * this.zoom];
  }

  // zoomAt changes zoom keeping the world point under (sx, sy) fixed.
  zoomAt(sx: number, sy: number, factor: number): void {
    const [wx, wy] = this.toWorld(sx, sy);
    this.zoom *= factor;
    this.zoom = Math.min(this.maxZoom, Math.max(this.minZoom, this.zoom));
    this.x = wx - sx / this.zoom;
    this.y = wy - sy / this.zoom;
    this.clamp();
  }

  centerOn(wx: number, wy: number): void {
    this.x = wx - this.viewW / this.zoom / 2;
    this.y = wy - this.viewH / this.zoom / 2;
    this.clamp();
  }

  pan(dx: number, dy: number): void {
    this.x += dx / this.zoom;
    this.y += dy / this.zoom;
    this.clamp();
  }

  // visible returns the world rectangle on screen: [x, y, w, h].
  visible(): [number, number, number, number] {
    return [this.x, this.y, this.viewW / this.zoom, this.viewH / this.zoom];
  }
}

// wheelFactor turns a wheel event's delta into a zoom factor, proportional
// to the delta so a trackpad's many small events zoom smoothly while a
// mouse notch (deltaY about 100 px) zooms about 1.16x. Line and page delta
// modes are converted to pixels; each event is capped at 1.25x either way.
export function wheelFactor(deltaY: number, deltaMode = 0): number {
  const px = deltaMode === 1 ? deltaY * 16 : deltaMode === 2 ? deltaY * 400 : deltaY;
  const f = Math.exp(-px * 0.0015);
  return Math.min(1.25, Math.max(1 / 1.25, f));
}
