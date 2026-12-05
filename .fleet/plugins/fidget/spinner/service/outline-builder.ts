import type { SpinnerDesign } from "../model/spinner-design";

/** A point of the body's outline, seen from above. */
export interface OutlinePoint {
  x: number;
  y: number;
  /** The direction away from the body there, of length 1. */
  nx: number;
  ny: number;
}

/** The longest straight piece an arc is made of, in mm. */
const RESOLUTION = 1.1;

/**
 * The outline of a spinner's body: a closed loop, counter-clockwise.
 *
 * Every lobe is part of a circle, and between two lobes a second circle that
 * touches both hollows the body out as far as the waist:
 *
 * ```
 *                 lobe i+1
 *                ╭───────╮
 *                │   ●   │
 *                ╰──╮ γ ╭╯        ● centre of a lobe, at lobeDistance
 *                  T ╲           ○ centre of the fillet's circle, between
 *       ╭────────╮    ○            the lobes at distance c from the middle
 *       │   ●  β ╞═T ╱           T where the circles touch: the outline
 *       ╰────────╯                 changes from one to the other
 *         lobe i
 * ```
 *
 * With α half the angle between two lobes, the fillet's radius r follows from
 * its circle touching a lobe's circle (their centres are `lobeRadius + r`
 * apart) and coming as close to the middle as the waist (`c = waist + r`).
 *
 * @param design - The spinner.
 * @returns The outline's points.
 */
export function buildOutline(design: SpinnerDesign): OutlinePoint[] {
  const { arms, lobeDistance: d, lobeRadius, waistRadius: waist } = design;
  const alpha = Math.PI / arms;
  const filletRadius = (waist * waist + d * d - 2 * waist * d * Math.cos(alpha) - lobeRadius * lobeRadius) / (2 * (lobeRadius - waist + d * Math.cos(alpha)));
  const c = waist + filletRadius;
  // Half of what a lobe's arc spans, seen from the lobe's centre.
  const beta = Math.atan2(c * Math.sin(alpha), c * Math.cos(alpha) - d);
  // Where a fillet's arc starts, seen from its circle's centre.
  const gamma = Math.atan2(d * Math.sin(alpha), d * Math.cos(alpha) - c);
  const filletSweep = 2 * Math.PI - 2 * gamma;

  const points: OutlinePoint[] = [];
  for (let arm = 0; arm < arms; arm++) {
    const phi = arm * 2 * alpha;
    const lobe = { x: d * Math.cos(phi), y: d * Math.sin(phi) };
    const lobeSteps = stepsOf(2 * beta, lobeRadius);
    for (let step = 0; step < lobeSteps; step++) {
      const angle = phi - beta + (2 * beta * step) / lobeSteps;
      const nx = Math.cos(angle);
      const ny = Math.sin(angle);
      points.push({ x: lobe.x + lobeRadius * nx, y: lobe.y + lobeRadius * ny, nx, ny });
    }
    const fillet = { x: c * Math.cos(phi + alpha), y: c * Math.sin(phi + alpha) };
    const filletSteps = stepsOf(filletSweep, filletRadius);
    for (let step = 0; step < filletSteps; step++) {
      const angle = phi + alpha - gamma - (filletSweep * step) / filletSteps;
      const dx = Math.cos(angle);
      const dy = Math.sin(angle);
      points.push({ x: fillet.x + filletRadius * dx, y: fillet.y + filletRadius * dy, nx: -dx, ny: -dy });
    }
  }
  return points;
}

/**
 * The same outline moved inwards, as it is higher up a rounded edge.
 *
 * @param outline - An outline.
 * @param inset - How far to move every point against its normal.
 * @returns The inner outline's points, one for each of the original's.
 */
export function insetOutline(outline: readonly OutlinePoint[], inset: number): OutlinePoint[] {
  return outline.map((p) => ({ ...p, x: p.x - p.nx * inset, y: p.y - p.ny * inset }));
}

/**
 * How many straight pieces to make an arc of.
 *
 * @param sweep - The angle it spans, in radians.
 * @param radius - Its radius.
 * @returns The number of pieces: enough to look round.
 */
function stepsOf(sweep: number, radius: number): number {
  return Math.max(4, Math.ceil((sweep * radius) / RESOLUTION), Math.ceil(sweep / (Math.PI / 24)));
}
