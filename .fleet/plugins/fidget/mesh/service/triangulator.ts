/** A point of a ground plan. */
export interface Point2 {
  x: number;
  y: number;
}

/** A flat shape cut into triangles. */
export interface Triangulation {
  /** The outline's points, then those of every hole in the order given. */
  points: Point2[];
  /** Three numbers of {@link points} for every triangle, counter-clockwise. */
  triangles: number[];
}

/** Below this, an area counts as none. In mm², of shapes a few cm across. */
const EPSILON = 1e-10;

/**
 * The area of a closed loop, with a sign.
 *
 * @param loop - The loop's points.
 * @returns The area: positive when the loop runs counter-clockwise.
 */
export function signedArea(loop: readonly Point2[]): number {
  let twice = 0;
  for (let i = 0; i < loop.length; i++) {
    const a = loop[i]!;
    const b = loop[(i + 1) % loop.length]!;
    twice += a.x * b.y - b.x * a.y;
  }
  return twice / 2;
}

/**
 * Cuts a flat shape with holes into triangles.
 *
 * Every hole is first joined to the outline by a cut there and back, which
 * leaves one loop without holes; then ears are clipped off that loop until
 * nothing is left.
 *
 * ```
 *   ┌───────────────┐        ┌───────────────┐
 *   │    ┌─────┐    │        │    ┌─────┐    │
 *   │    │ hole│    │  ───►  │    │     ╞════╡  a cut there and back
 *   │    └─────┘    │        │    └─────┘    │
 *   └───────────────┘        └───────────────┘
 * ```
 *
 * @param outline - The shape's outer loop, in either direction.
 * @param holes - The loops of its holes, inside the outline and apart from each other.
 * @returns The triangles.
 */
export function triangulate(outline: readonly Point2[], holes: readonly (readonly Point2[])[] = []): Triangulation {
  const points: Point2[] = [...outline];
  let loop = numbered(0, outline.length, signedArea(outline) < 0);
  const holeLoops = holes.map((hole) => {
    const first = points.length;
    points.push(...hole);
    return numbered(first, hole.length, signedArea(hole) > 0);
  });
  // Rightmost first, so that a hole's cut never has to pass one not yet joined.
  holeLoops.sort((a, b) => rightmost(points, b) - rightmost(points, a));
  holeLoops.forEach((hole, i) => {
    loop = joinHole(points, loop, hole, holeLoops.slice(i + 1));
  });
  return { points, triangles: clipEars(points, loop) };
}

// ===========================================
// Loops
// ===========================================

/**
 * The numbers of a loop's points.
 *
 * @param first - The number of its first point.
 * @param count - How many points it has.
 * @param reversed - Whether to list them backwards.
 * @returns The numbers.
 */
function numbered(first: number, count: number, reversed: boolean): number[] {
  const loop = Array.from({ length: count }, (_, i) => first + i);
  return reversed ? loop.reverse() : loop;
}

/**
 * The greatest x of a loop.
 *
 * @param points - All points.
 * @param loop - The loop's point numbers.
 * @returns Its greatest x.
 */
function rightmost(points: readonly Point2[], loop: readonly number[]): number {
  return loop.reduce((max, i) => Math.max(max, points[i]!.x), -Infinity);
}

/**
 * Twice the area of the triangle a → b → c, with a sign.
 *
 * @param a - The first corner.
 * @param b - The second corner.
 * @param c - The third corner.
 * @returns Positive when c is to the left of a → b.
 */
function turnOf(a: Point2, b: Point2, c: Point2): number {
  return (b.x - a.x) * (c.y - a.y) - (b.y - a.y) * (c.x - a.x);
}

/**
 * Whether two points are at the same place.
 *
 * @param a - A point.
 * @param b - Another point.
 * @returns True when they coincide.
 */
function same(a: Point2, b: Point2): boolean {
  return a.x === b.x && a.y === b.y;
}

// ===========================================
// Joining holes
// ===========================================

/**
 * Joins a hole to the loop by the shortest cut that crosses nothing.
 *
 * @param points - All points.
 * @param loop - The loop so far, counter-clockwise.
 * @param hole - The hole to join, clockwise.
 * @param others - The holes that are not joined yet.
 * @returns The loop with the hole in it.
 */
function joinHole(points: readonly Point2[], loop: readonly number[], hole: readonly number[], others: readonly (readonly number[])[]): number[] {
  const cuts: { at: number; to: number; length: number }[] = [];
  for (let at = 0; at < loop.length; at++) {
    for (let to = 0; to < hole.length; to++) {
      const a = points[loop[at]!]!;
      const b = points[hole[to]!]!;
      cuts.push({ at, to, length: (a.x - b.x) ** 2 + (a.y - b.y) ** 2 });
    }
  }
  cuts.sort((a, b) => a.length - b.length);
  const obstacles = [loop, hole, ...others];
  const cut = cuts.find((c) => isClearCut(points, loop, c.at, hole[c.to]!, obstacles)) ?? cuts[0];
  if (!cut) return [...loop];
  return [...loop.slice(0, cut.at + 1), ...hole.slice(cut.to), ...hole.slice(0, cut.to + 1), ...loop.slice(cut.at)];
}

/**
 * Whether a cut from a point of the loop runs through the shape's inside and
 * crosses no edge.
 *
 * @param points - All points.
 * @param loop - The loop, counter-clockwise.
 * @param at - The place in the loop where the cut starts.
 * @param target - The number of the point where it ends.
 * @param obstacles - The loops whose edges it may not cross.
 * @returns True when the cut is a good one.
 */
function isClearCut(points: readonly Point2[], loop: readonly number[], at: number, target: number, obstacles: readonly (readonly number[])[]): boolean {
  const n = loop.length;
  const from = loop[at]!;
  const a = points[from]!;
  const b = points[target]!;
  if (!isInCorner(points[loop[(at + n - 1) % n]!]!, a, points[loop[(at + 1) % n]!]!, b)) return false;
  for (const obstacle of obstacles) {
    for (let i = 0; i < obstacle.length; i++) {
      const p = obstacle[i]!;
      const q = obstacle[(i + 1) % obstacle.length]!;
      if (p === from || q === from || p === target || q === target) continue;
      if (touches(a, b, points[p]!, points[q]!)) return false;
    }
  }
  return true;
}

/**
 * Whether a point is seen from a corner of a counter-clockwise loop through
 * the loop's inside.
 *
 * @param before - The corner's previous point.
 * @param corner - The corner.
 * @param after - The corner's next point.
 * @param target - The point looked at.
 * @returns True when the direction to it lies within the corner.
 */
function isInCorner(before: Point2, corner: Point2, after: Point2, target: Point2): boolean {
  if (turnOf(before, corner, after) >= 0) return turnOf(before, corner, target) > 0 && turnOf(corner, after, target) > 0;
  return !(turnOf(before, corner, target) <= 0 && turnOf(corner, after, target) <= 0);
}

/**
 * Whether two stretches cross or touch.
 *
 * @param a - The first stretch's start.
 * @param b - The first stretch's end.
 * @param c - The second stretch's start.
 * @param d - The second stretch's end.
 * @returns True when they have a point in common; also, to be safe, for some that lie in line apart.
 */
function touches(a: Point2, b: Point2, c: Point2, d: Point2): boolean {
  return turnOf(a, b, c) * turnOf(a, b, d) <= 0 && turnOf(c, d, a) * turnOf(c, d, b) <= 0;
}

// ===========================================
// Clipping ears
// ===========================================

/**
 * Cuts a loop without holes into triangles by clipping off, again and again, a
 * corner that nothing else pokes into.
 *
 * @param points - All points.
 * @param loop - The loop, counter-clockwise.
 * @returns Three point numbers for every triangle.
 */
function clipEars(points: readonly Point2[], loop: readonly number[]): number[] {
  const rest = [...loop];
  const triangles: number[] = [];
  let at = 0;
  let misses = 0;
  while (rest.length > 3) {
    const n = rest.length;
    at %= n;
    const before = rest[(at + n - 1) % n]!;
    const corner = rest[at]!;
    const after = rest[(at + 1) % n]!;
    const area = turnOf(points[before]!, points[corner]!, points[after]!);
    const flat = Math.abs(area) <= EPSILON;
    // Having gone around without finding an ear, the shape is not quite
    // sound: take any corner that turns the right way rather than stop.
    const forced = misses > n && area > EPSILON;
    if (flat || forced || isEar(points, rest, before, corner, after)) {
      if (!flat) triangles.push(before, corner, after);
      rest.splice(at, 1);
      misses = 0;
    } else {
      at++;
      if (++misses > 2 * n) break;
    }
  }
  if (rest.length === 3) triangles.push(rest[0]!, rest[1]!, rest[2]!);
  return triangles;
}

/**
 * Whether a corner can be clipped off: it turns left and no other point of
 * the loop is in its triangle.
 *
 * @param points - All points.
 * @param loop - The loop that is left.
 * @param before - The number of the corner's previous point.
 * @param corner - The number of the corner's point.
 * @param after - The number of the corner's next point.
 * @returns True when it is an ear.
 */
function isEar(points: readonly Point2[], loop: readonly number[], before: number, corner: number, after: number): boolean {
  const a = points[before]!;
  const b = points[corner]!;
  const c = points[after]!;
  if (turnOf(a, b, c) <= EPSILON) return false;
  for (const other of loop) {
    const p = points[other]!;
    if (same(p, a) || same(p, b) || same(p, c)) continue;
    if (turnOf(a, b, p) >= 0 && turnOf(b, c, p) >= 0 && turnOf(c, a, p) >= 0) return false;
  }
  return true;
}
