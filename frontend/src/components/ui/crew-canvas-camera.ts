/*
 * Pure math and DOM geometry helpers for the Crew canvas camera.
 *
 * The Crew map is DOM cards, not a 2D canvas, but uses the same camera rules:
 *   - the smallest zoom is the whole-tree fit scale, so the map can never
 *     shrink into a tiny stamp;
 *   - zoom is spring-driven toward a target, and pushing past either bound
 *     stretches elastically and springs back;
 *   - flying to a card uses a constant-speed logarithmic zoom/pan path;
 *   - the camera stays inside soft bounds around the tree while panning.
 */

export interface CrewCanvasCamera {
  x: number;
  y: number;
  zoom: number;
}

export interface CrewCanvasGeometry {
  /** canvas viewport size in css pixels */
  vw: number;
  vh: number;
  /** unscaled tree (content) size in css pixels */
  tw: number;
  th: number;
  /** scale that fits the whole tree in the viewport with padding */
  fit: number;
  /** resting zoom range; fit <= minZoom <= maxZoom */
  minZoom: number;
  maxZoom: number;
}

export interface CrewCanvasRange {
  x: [number, number];
  y: [number, number];
}

export const CREW_CANVAS_PADDING = 24;
export const CREW_CANVAS_MAX_ZOOM = 2;
/** Safety floor when the element has not been measured yet. */
export const CREW_CANVAS_MIN_ZOOM = 0.08;
export const CREW_CANVAS_PAN_BAND = 140;
export const CREW_CANVAS_FOCUS_ZOOM = 1.15;

export const crewClamp = (v: number, lo: number, hi: number) =>
  v < lo ? lo : v > hi ? hi : v;

/** Rubber band: how far past `limit` an edge actually gets. */
export const crewRubberBand = (dist: number, limit: number) =>
  limit <= 0 || dist <= 0 ? 0 : (1 - 1 / ((0.55 * dist) / limit + 1)) * limit;

export const crewEaseInOut = (t: number) =>
  t < 0.5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2;

export function crewCanvasGeometry(
  canvas: HTMLElement | null,
  tree: HTMLElement | null,
): CrewCanvasGeometry {
  const vw = canvas?.clientWidth ?? 0;
  const vh = canvas?.clientHeight ?? 0;
  const tw = tree?.offsetWidth ?? 0;
  const th = tree?.offsetHeight ?? 0;
  let fit = 1;
  if (vw > 2 && vh > 2 && tw > 0 && th > 0) {
    const raw = Math.min(
      1,
      (vw - CREW_CANVAS_PADDING * 2) / tw,
      (vh - CREW_CANVAS_PADDING * 2) / th,
    );
    fit = Math.max(CREW_CANVAS_MIN_ZOOM, raw);
  }
  const maxZoom = Math.max(CREW_CANVAS_MAX_ZOOM, fit);
  return { vw, vh, tw, th, fit, minZoom: fit, maxZoom };
}

/** Allowed translation (tree origin on screen) at a zoom.
 *
 *  At the fit floor the whole tree is locked to the centre. Above it the
 *  camera can pan freely enough to bring any card to the centre, while the
 *  soft bounds keep part of the tree on screen. */
export function crewCanvasOffsetRange(
  g: CrewCanvasGeometry,
  zoom: number,
): CrewCanvasRange {
  const cx = (g.vw - g.tw * zoom) / 2;
  const cy = (g.vh - g.th * zoom) / 2;
  if (!(zoom > g.minZoom + 0.0005) || g.vw <= 0 || g.vh <= 0) {
    return { x: [cx, cx], y: [cy, cy] };
  }
  const minVisible = Math.max(
    48,
    Math.min(140, Math.min(g.vw, g.vh) * 0.18),
  );
  let x0 = minVisible - g.tw * zoom;
  let x1 = g.vw - minVisible;
  let y0 = minVisible - g.th * zoom;
  let y1 = g.vh - minVisible;
  // Keep the centred position reachable even in a tiny stage or tiny tree.
  x0 = Math.min(x0, cx);
  x1 = Math.max(x1, cx);
  y0 = Math.min(y0, cy);
  y1 = Math.max(y1, cy);
  return { x: [x0, x1], y: [y0, y1] };
}

/** Apply rubber-band resistance once a panned position leaves its range. */
export function crewBandOffset(
  value: number,
  range: [number, number],
  limit = CREW_CANVAS_PAN_BAND,
): number {
  if (value < range[0]) {
    return range[0] - crewRubberBand(range[0] - value, limit);
  }
  if (value > range[1]) {
    return range[1] + crewRubberBand(value - range[1], limit);
  }
  return value;
}

/* Constant-speed logarithmic zoom/pan path (van Wijk & Nuij). */
export function crewZoomPath(
  from: [number, number, number],
  to: [number, number, number],
  speed = 1.35,
): (t: number) => [number, number, number] {
  const [x0, y0, w0] = from;
  const [x1, y1, w1] = to;
  const dx = x1 - x0;
  const dy = y1 - y0;
  const d2 = dx * dx + dy * dy;
  const u1 = speed * speed;
  const u2 = u1 * u1;

  if (d2 < (1e-4 * Math.min(w0, w1)) ** 2) {
    const k = Math.log(w1 / w0) / speed;
    return (t) => [
      x0 + t * dx,
      y0 + t * dy,
      w0 * Math.exp(speed * t * k),
    ];
  }

  const d = Math.sqrt(d2);
  const b0 = (w1 * w1 - w0 * w0 + u2 * d2) / (2 * w0 * u1 * d);
  const b1 = (w1 * w1 - w0 * w0 - u2 * d2) / (2 * w1 * u1 * d);
  const r0 = Math.log(Math.sqrt(b0 * b0 + 1) - b0);
  const r1 = (Math.log(Math.sqrt(b1 * b1 + 1) - b1) - r0) / speed;
  const cosh0 = Math.cosh(r0);
  const sinh0 = Math.sinh(r0);

  return (t) => {
    const k = t * r1;
    const n = (w0 / (u1 * d)) * (cosh0 * Math.tanh(speed * k + r0) - sinh0);
    return [
      x0 + n * dx,
      y0 + n * dy,
      (w0 * cosh0) / Math.cosh(speed * k + r0),
    ];
  };
}
