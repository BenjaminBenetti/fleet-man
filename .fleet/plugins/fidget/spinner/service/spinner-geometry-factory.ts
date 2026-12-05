import type { MeshData, SurfacePoint } from "../../mesh/model/mesh-data";
import { addLathe, arc, line, mirror, type Axis, type ProfilePoint, type ProfileSegment } from "../../mesh/service/lathe";
import { MeshBuilder } from "../../mesh/service/mesh-builder";
import { triangulate, type Point2 } from "../../mesh/service/triangulator";
import { Material } from "../model/material";
import type { SpinnerDesign } from "../model/spinner-design";
import { buildOutline, insetOutline, type OutlinePoint } from "./outline-builder";

/**
 * A spinner's shape, in two parts. Both have the spinner's axis as their y
 * axis and the middle of the body at height 0.
 *
 * ```
 *        ╭──────╮  cap ┐
 *   ╭────┴──────┴────╮ │ stator: held still
 *   │ ◎    body    ◎ │ │
 *   ╰────┬──────┬────╯ │ rotor: the body and all bearings
 *        ╰──────╯  cap ┘
 * ```
 */
export interface SpinnerGeometry {
  /** What turns: the body with its bearings. */
  rotor: MeshData;
  /** What is held: the two finger caps. */
  stator: MeshData;
}

/** How many flat pieces a round part is made of. */
const SIDES = 56;

/** How many bands a rounded edge of the body is made of. */
const EDGE_STEPS = 6;

/** How many bands the hollow of a cap is made of. */
const DISH_STEPS = 10;

/**
 * Makes the meshes of a spinner.
 *
 * @param design - The spinner.
 * @returns Its rotor and its stator.
 */
export function buildSpinnerGeometry(design: SpinnerDesign): SpinnerGeometry {
  const rotor = new MeshBuilder();
  const outline = buildOutline(design);
  const hub: Axis = { x: 0, y: 0 };
  const lobes: Axis[] = Array.from({ length: design.arms }, (_, arm) => {
    const angle = (2 * Math.PI * arm) / design.arms;
    return { x: design.lobeDistance * Math.cos(angle), y: design.lobeDistance * Math.sin(angle) };
  });

  addBodySides(rotor, design, outline);
  addBodyFaces(rotor, design, outline, [hub, ...lobes]);
  for (const axis of [hub, ...lobes]) addLathe(rotor, holeProfile(design), axis, SIDES);
  addLathe(rotor, bearingProfile(design, false), hub, SIDES);
  for (const axis of lobes) addLathe(rotor, bearingProfile(design, true), axis, SIDES);

  const stator = new MeshBuilder();
  const cap = capProfile(design);
  addLathe(stator, cap, hub, SIDES);
  addLathe(stator, mirror(cap), hub, SIDES);

  return { rotor: rotor.build(), stator: stator.build() };
}

// ===========================================
// The body
// ===========================================

/**
 * Adds the body's wall with its two rounded edges.
 *
 * A cut through the edge of the body, with the angle that every band's normal
 * makes with the table:
 *
 * ```
 *         +90° ──╮
 *                 ╲  upper rounded edge
 *           0°     │
 *                  │ wall
 *           0°     │
 *                 ╱  lower rounded edge
 *         -90° ──╯
 * ```
 *
 * @param builder - The mesh to add to.
 * @param design - The spinner.
 * @param outline - The body's outline.
 */
function addBodySides(builder: MeshBuilder, design: SpinnerDesign, outline: readonly OutlinePoint[]): void {
  const half = design.thickness / 2;
  const edge = design.edgeRadius;
  const levels: { tilt: number; height: number }[] = [];
  for (let step = 0; step <= EDGE_STEPS; step++) {
    const tilt = (-Math.PI / 2) * (1 - step / EDGE_STEPS);
    levels.push({ tilt, height: -(half - edge) + edge * Math.sin(tilt) });
  }
  for (let step = 0; step <= EDGE_STEPS; step++) {
    const tilt = ((Math.PI / 2) * step) / EDGE_STEPS;
    levels.push({ tilt, height: half - edge + edge * Math.sin(tilt) });
  }
  const loops = levels.map(({ tilt, height }) => {
    const inset = edge * (1 - Math.cos(tilt));
    return outline.map((p): SurfacePoint => ({
      position: [p.x - p.nx * inset, height, -(p.y - p.ny * inset)],
      normal: [p.nx * Math.cos(tilt), Math.sin(tilt), -p.ny * Math.cos(tilt)],
      tangent: [-p.ny, 0, -p.nx],
    }));
  });
  for (let i = 0; i + 1 < loops.length; i++) builder.addBand(loops[i]!, loops[i + 1]!, Material.Body);
}

/**
 * Adds the body's flat upper and lower faces, with holes for the bearings.
 *
 * @param builder - The mesh to add to.
 * @param design - The spinner.
 * @param outline - The body's outline.
 * @param axes - Where the bearings are.
 */
function addBodyFaces(builder: MeshBuilder, design: SpinnerDesign, outline: readonly OutlinePoint[], axes: readonly Axis[]): void {
  const half = design.thickness / 2;
  const holeRadius = design.bearing.outerRadius + design.holeChamfer;
  const holes = axes.map((axis) => circle(axis, holeRadius));
  const { points, triangles } = triangulate(insetOutline(outline, design.edgeRadius), holes);
  for (const up of [1, -1]) {
    const first = points.map((p) => builder.addVertex({ position: [p.x, up * half, -p.y], normal: [0, up, 0], tangent: [1, 0, 0] }, Material.Body))[0] ?? 0;
    for (let i = 0; i + 2 < triangles.length; i += 3) {
      const a = first + triangles[i]!;
      const b = first + triangles[i + 1]!;
      const c = first + triangles[i + 2]!;
      // What is counter-clockwise from above is clockwise from below.
      if (up > 0) builder.addTriangle(a, b, c);
      else builder.addTriangle(a, c, b);
    }
  }
}

/**
 * A circle in the ground plan, with the points that a turned part has there.
 *
 * @param axis - Its centre.
 * @param radius - Its radius.
 * @returns Its points, counter-clockwise.
 */
function circle(axis: Axis, radius: number): Point2[] {
  return Array.from({ length: SIDES }, (_, side) => {
    const angle = (2 * Math.PI * side) / SIDES;
    return { x: axis.x + radius * Math.cos(angle), y: axis.y + radius * Math.sin(angle) };
  });
}

/**
 * The cross-section of a bearing's hole in the body: a wall with a bevel at
 * either end.
 *
 * @param design - The spinner.
 * @returns The cross-section.
 */
function holeProfile(design: SpinnerDesign): ProfileSegment[] {
  const half = design.thickness / 2;
  const radius = design.bearing.outerRadius;
  const chamfer = design.holeChamfer;
  return [
    line(radius + chamfer, half, radius, half - chamfer, Material.Body),
    line(radius, half - chamfer, radius, -(half - chamfer), Material.Body),
    line(radius, -(half - chamfer), radius + chamfer, -half, Material.Body),
  ];
}

// ===========================================
// Bearings and caps
// ===========================================

/**
 * The cross-section of a ball bearing: two steel races with a dark shield
 * between them, lying a little lower.
 *
 * ```
 *    bore      inner race     shield      outer race
 *     │       ╭─────────╮               ╭───────────╮
 *     │       │         ╰───────────────╯           │
 *     │       │                                     │
 * ```
 *
 * @param design - The spinner.
 * @param open - Whether one can look through its bore; a bearing under a cap needs none.
 * @returns The cross-section.
 */
function bearingProfile(design: SpinnerDesign, open: boolean): ProfileSegment[] {
  const b = design.bearing;
  const half = design.thickness / 2;
  // A hair smaller than its hole, so that the two walls are not in the same place.
  const outer = b.outerRadius - 0.04;
  const upper: ProfileSegment[] = [
    line(outer, half - b.chamfer, outer - b.chamfer, half, Material.Steel),
    line(outer - b.chamfer, half, b.shieldOuterRadius, half, Material.Steel),
    line(b.shieldOuterRadius, half, b.shieldOuterRadius, half - b.shieldRecess, Material.Steel),
    line(b.shieldOuterRadius, half - b.shieldRecess, b.shieldInnerRadius, half - b.shieldRecess, Material.Shield),
    line(b.shieldInnerRadius, half - b.shieldRecess, b.shieldInnerRadius, half, Material.Steel),
    line(b.shieldInnerRadius, half, b.boreRadius + b.chamfer, half, Material.Steel),
    line(b.boreRadius + b.chamfer, half, b.boreRadius, half - b.chamfer, Material.Steel),
  ];
  const bore = open ? [line(b.boreRadius, half - b.chamfer, b.boreRadius, -(half - b.chamfer), Material.Steel)] : [];
  return [...upper, ...bore, ...mirror(upper)];
}

/**
 * The cross-section of the upper finger cap: a disc with rounded edges and a
 * shallow hollow for the finger.
 *
 * ```
 *        rim   hollow    rim
 *      ╭────╲___________╱────╮
 *      │                     │
 *      ╰─────────────────────╯
 * ```
 *
 * @param design - The spinner.
 * @returns The cross-section.
 */
function capProfile(design: SpinnerDesign): ProfileSegment[] {
  const c = design.cap;
  const bottom = design.thickness / 2 + c.clearance;
  const top = design.thickness / 2 + c.height;
  const flat = c.radius - c.edgeRadius;
  const dish = flat - c.rimWidth;
  const quarter = Math.PI / 2;
  return [
    line(design.bearing.boreRadius, bottom, flat, bottom, Material.Cap),
    ...arc(flat, bottom + c.edgeRadius, c.edgeRadius, -quarter, 0, 5, Material.Cap),
    line(c.radius, bottom + c.edgeRadius, c.radius, top - c.edgeRadius, Material.Cap),
    ...arc(flat, top - c.edgeRadius, c.edgeRadius, 0, quarter, 5, Material.Cap),
    line(flat, top, dish, top, Material.Cap),
    ...dishProfile(dish, top, c.dishDepth),
  ];
}

/**
 * The cross-section of a cap's hollow, from its rim to the axis.
 *
 * @param radius - The hollow's radius.
 * @param rim - The height of its rim.
 * @param depth - How deep it is in the middle.
 * @returns The cross-section, shaded smoothly.
 */
function dishProfile(radius: number, rim: number, depth: number): ProfileSegment[] {
  const at = (step: number): ProfilePoint => {
    const r = radius * (1 - step / DISH_STEPS);
    // A parabola: its slope gives the direction the surface faces.
    const slope = (2 * depth * r) / (radius * radius);
    const length = Math.hypot(slope, 1);
    return { radius: r, height: rim - depth * (1 - (r * r) / (radius * radius)), normal: [-slope / length, 1 / length] };
  };
  return Array.from({ length: DISH_STEPS }, (_, step) => ({ from: at(step), to: at(step + 1), material: Material.Cap }));
}
