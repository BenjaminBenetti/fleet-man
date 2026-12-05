import type { SurfacePoint } from "../model/mesh-data";
import type { MeshBuilder } from "./mesh-builder";

/** A point of a turned part's cross-section. */
export interface ProfilePoint {
  /** Its distance from the axis. */
  radius: number;
  /** Its height along the axis. */
  height: number;
  /** The surface's direction there, away from the axis and upwards; of length 1. */
  normal: readonly [number, number];
}

/** A stretch of a cross-section, which turns into a band. */
export interface ProfileSegment {
  from: ProfilePoint;
  to: ProfilePoint;
  /** The number of the material it is made of. */
  material: number;
}

/** A vertical axis, by where it meets the ground plan. */
export interface Axis {
  /** Its x in the ground plan. */
  x: number;
  /** Its y in the ground plan, which is world `-z`. */
  y: number;
}

/**
 * A straight stretch of a cross-section.
 *
 * A cross-section is drawn counter-clockwise around the material, with the
 * axis on the left:
 *
 * ```
 *   height
 *     ▲      ◄──── top
 *     │     │      ▲
 *     │     ▼      │ outside
 *     │    inside ─┘
 *     └──────────────► radius
 * ```
 *
 * @param fromRadius - Where it starts.
 * @param fromHeight - Where it starts.
 * @param toRadius - Where it ends.
 * @param toHeight - Where it ends.
 * @param material - The number of the material it is made of.
 * @returns The segment, facing away from the material.
 */
export function line(fromRadius: number, fromHeight: number, toRadius: number, toHeight: number, material: number): ProfileSegment {
  const dr = toRadius - fromRadius;
  const dh = toHeight - fromHeight;
  const length = Math.hypot(dr, dh) || 1;
  const normal = [dh / length, -dr / length] as const;
  return {
    from: { radius: fromRadius, height: fromHeight, normal },
    to: { radius: toRadius, height: toHeight, normal },
    material,
  };
}

/**
 * A rounded edge of a cross-section: part of a circle, shaded smoothly.
 *
 * @param centerRadius - The circle's centre.
 * @param centerHeight - The circle's centre.
 * @param radius - The circle's radius.
 * @param fromAngle - Where it starts, in radians; 0 points away from the axis and π/2 up.
 * @param toAngle - Where it ends; greater than `fromAngle`.
 * @param steps - How many straight pieces to make it of.
 * @param material - The number of the material it is made of.
 * @returns The segments.
 */
export function arc(centerRadius: number, centerHeight: number, radius: number, fromAngle: number, toAngle: number, steps: number, material: number): ProfileSegment[] {
  const at = (step: number): ProfilePoint => {
    const angle = fromAngle + ((toAngle - fromAngle) * step) / steps;
    const normal = [Math.cos(angle), Math.sin(angle)] as const;
    return { radius: centerRadius + radius * normal[0], height: centerHeight + radius * normal[1], normal };
  };
  return Array.from({ length: steps }, (_, step) => ({ from: at(step), to: at(step + 1), material }));
}

/**
 * The same cross-section upside down: what is above the middle plane goes
 * below it.
 *
 * @param segments - A cross-section.
 * @returns Its mirror image, drawn counter-clockwise like the original.
 */
export function mirror(segments: readonly ProfileSegment[]): ProfileSegment[] {
  const flip = (p: ProfilePoint): ProfilePoint => ({ radius: p.radius, height: -p.height, normal: [p.normal[0], -p.normal[1]] });
  return segments.map((s) => ({ from: flip(s.to), to: flip(s.from), material: s.material })).reverse();
}

/**
 * The loop of points that a cross-section's point makes when it is turned
 * around an axis.
 *
 * @param point - The cross-section's point.
 * @param axis - The axis to turn it around.
 * @param sides - How many points the loop has.
 * @returns The loop, counter-clockwise seen from above.
 */
export function turn(point: ProfilePoint, axis: Axis, sides: number): SurfacePoint[] {
  return Array.from({ length: sides }, (_, side) => {
    const angle = (2 * Math.PI * side) / sides;
    const c = Math.cos(angle);
    const s = Math.sin(angle);
    return {
      position: [axis.x + point.radius * c, point.height, -(axis.y + point.radius * s)],
      normal: [point.normal[0] * c, point.normal[1], -point.normal[0] * s],
      tangent: [-s, 0, -c],
    };
  });
}

/**
 * Adds a turned part to a mesh: a cross-section swept around a vertical axis.
 *
 * @param builder - The mesh to add to.
 * @param segments - The cross-section, as {@link line} draws it.
 * @param axis - The axis to turn it around.
 * @param sides - How many flat pieces a full turn is made of.
 */
export function addLathe(builder: MeshBuilder, segments: readonly ProfileSegment[], axis: Axis, sides: number): void {
  for (const segment of segments) {
    builder.addBand(turn(segment.from, axis, sides), turn(segment.to, axis, sides), segment.material);
  }
}
