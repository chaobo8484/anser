/* Rounded orthogonal routes — a port of archify's `roundedPath`
   (renderers/shared/geometry.mjs): a polyline of vertices becomes an
   M/L/Q command string where every corner is a quadratic bend of the given
   radius, clamped to half of each adjoining segment so short segments never
   produce overlapping curves (r < 1 falls back to a sharp L). */

export type Pt2 = [number, number];

/** the corner walker: yields (end, control?) pairs between vertices */
function walkRoundedPath(
  points: Pt2[],
  radius: number,
  append: (end: Pt2, control?: Pt2) => void,
) {
  for (let i = 1; i < points.length - 1; i += 1) {
    const [px, py] = points[i - 1];
    const [cx, cy] = points[i];
    const [nx, ny] = points[i + 1];
    const prevLen = Math.hypot(cx - px, cy - py);
    const nextLen = Math.hypot(nx - cx, ny - cy);
    if (!prevLen || !nextLen) {
      append(points[i]);
      continue;
    }
    const r = Math.min(radius, prevLen / 2, nextLen / 2);
    if (r < 1) {
      append(points[i]);
      continue;
    }
    const before: Pt2 = [cx - ((cx - px) / prevLen) * r, cy - ((cy - py) / prevLen) * r];
    const after: Pt2 = [cx + ((nx - cx) / nextLen) * r, cy + ((ny - cy) / nextLen) * r];
    append(before);
    append(after, points[i]);
  }
  if (points.length > 1) append(points[points.length - 1]);
}

/** a polyline with rounded corners → an SVG path string */
export function roundedPath(points: Pt2[], radius: number): string {
  if (points.length < 2) return "";
  if (points.length < 3 || radius <= 0) {
    return points.map((p, i) => `${i ? "L" : "M"} ${p[0]} ${p[1]}`).join(" ");
  }
  const commands = [`M ${points[0][0]} ${points[0][1]}`];
  walkRoundedPath(points, radius, (end, control) => {
    commands.push(
      control ? `Q ${control[0]} ${control[1]} ${end[0]} ${end[1]}` : `L ${end[0]} ${end[1]}`,
    );
  });
  return commands.join(" ");
}

/** the same route as `points` pairs, for data attributes / hit testing */
export const pointsAttr = (points: Pt2[]) =>
  points.map(([x, y]) => `${+x.toFixed(2)},${+y.toFixed(2)}`).join(";");
