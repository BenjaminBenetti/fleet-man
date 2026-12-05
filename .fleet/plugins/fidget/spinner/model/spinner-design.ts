/** A ball bearing, as it sits in the body. All lengths in mm. */
export interface BearingDesign {
  /** The radius of the hole it is pressed into. */
  outerRadius: number;
  /** Where the outer race ends and the shield begins. */
  shieldOuterRadius: number;
  /** Where the shield ends and the inner race begins. */
  shieldInnerRadius: number;
  /** The radius of the hole through it. */
  boreRadius: number;
  /** How far the shield lies below the races. */
  shieldRecess: number;
  /** The width of its bevelled edges. */
  chamfer: number;
}

/** A finger cap: the button in the middle that is held while the rest turns. */
export interface CapDesign {
  radius: number;
  /** How far it stands above the body. */
  height: number;
  /** The gap between it and the bearing below. */
  clearance: number;
  /** The radius of its rounded edge. */
  edgeRadius: number;
  /** How deep the hollow for the finger is. */
  dishDepth: number;
  /** The width of the flat rim around the hollow. */
  rimWidth: number;
}

/**
 * The measures of a spinner, in mm.
 *
 * Seen from above, with three arms:
 *
 * ```
 *              ╭───────╮
 *              │ lobe  │ ◄─ lobeRadius
 *              ╰╮     ╭╯
 *          waist ╲   ╱ ◄──── a fillet joins the lobes
 *        ╭───────╯ ● ╰───────╮
 *        │ lobe   hub   lobe │
 *        ╰───────╯   ╰───────╯
 *              ├──────────┤
 *              lobeDistance
 * ```
 */
export interface SpinnerDesign {
  /** How many lobes it has. */
  arms: number;
  /** From the middle to a lobe's centre. */
  lobeDistance: number;
  lobeRadius: number;
  /** How close the outline comes to the middle, between two lobes. */
  waistRadius: number;
  thickness: number;
  /** The radius of the body's rounded edges. */
  edgeRadius: number;
  /** The width of the bevel around a bearing's hole. */
  holeChamfer: number;
  bearing: BearingDesign;
  cap: CapDesign;
}

/** The numbers of arms there are designs for. */
export const ARM_CHOICES = [2, 3, 4, 5] as const;

/** The number of arms of the spinner everybody knows. */
export const DEFAULT_ARMS = 3;

/** How far the lobes are from the middle, so that they do not crowd each other. */
const LOBE_DISTANCE: Record<number, number> = { 2: 27, 3: 26, 4: 28, 5: 31 };

/**
 * The design of a spinner with so many arms.
 *
 * @param arms - How many arms; one that there is no design for gives the usual three.
 * @returns The design.
 */
export function designFor(arms: number): SpinnerDesign {
  const known = (ARM_CHOICES as readonly number[]).includes(arms) ? arms : DEFAULT_ARMS;
  return {
    arms: known,
    lobeDistance: LOBE_DISTANCE[known] ?? 26,
    lobeRadius: 14,
    waistRadius: 13.5,
    thickness: 7,
    edgeRadius: 1.4,
    holeChamfer: 0.5,
    bearing: { outerRadius: 11, shieldOuterRadius: 9.2, shieldInnerRadius: 5.8, boreRadius: 4, shieldRecess: 0.45, chamfer: 0.3 },
    cap: { radius: 10.2, height: 2.2, clearance: 0.35, edgeRadius: 0.7, dishDepth: 0.8, rimWidth: 0.6 },
  };
}

/**
 * How far the spinner reaches from its axis.
 *
 * @param design - The spinner.
 * @returns The radius of the circle it sweeps.
 */
export function outerRadius(design: SpinnerDesign): number {
  return design.lobeDistance + design.lobeRadius;
}

/**
 * How high the middle of the body is above the table, with the spinner
 * resting on its lower cap.
 *
 * @param design - The spinner.
 * @returns The height.
 */
export function rideHeight(design: SpinnerDesign): number {
  return design.thickness / 2 + design.cap.height;
}
