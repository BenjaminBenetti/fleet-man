/** The turn between two pictures that still looks sharp, in radians. */
const SHARP = 0.012;

/** The most of the last frame's blur that is kept. */
const MOST_KEPT = 0.86;

/** The golden ratio's fraction: steps of it never fall where one fell before. */
const GOLDEN = 0.6180339887;

/** At which angles to draw a turning rotor within one frame. */
export interface MotionSamples {
  /** The rotor's angles, in radians; a single one when it hardly moved. */
  angles: number[];
  /**
   * How much of the frame before to leave in the picture, from 0 to 1: more
   * than 0 when the frame alone has too few pictures for a smooth blur.
   */
  persistence: number;
}

/**
 * Chooses the angles at which a turning rotor is drawn within one frame, so
 * that the pictures laid over each other show its blur.
 *
 * ```
 *   last frame                     this frame
 *       │·······│·······│·······│·······│      one picture per ·······
 *      from                             to
 * ```
 *
 * A rotor with n arms looks the same every n-th of a turn. When it turns by
 * more than that within a frame, pictures spread over one n-th show all there
 * is to see, however fast it goes.
 *
 * When there may not be as many pictures as a smooth blur takes, each frame's
 * pictures are shifted against those of the frame before, and the frames are
 * blended: over a few frames the gaps fill in.
 *
 * ```
 *   frame 1   │   │   │   │
 *   frame 2     │   │   │   │       blended:  │││││││││││
 *   frame 3    │   │   │   │
 * ```
 */
export class MotionSampler {
  // ===========================================
  // Fields
  // ===========================================

  /** How far this frame's pictures are shifted, as a share of the gap between two. */
  private shift = 0;

  // ===========================================
  // Public methods
  // ===========================================

  /**
   * The angles to draw the rotor at.
   *
   * @param from - Its angle at the last frame, in radians.
   * @param to - Its angle now.
   * @param arms - How many arms it has.
   * @param most - The most pictures there may be.
   * @returns The angles, and how much of the frame before to keep.
   */
  sample(from: number, to: number, arms: number, most: number): MotionSamples {
    const sweep = to - from;
    const span = Math.min(Math.abs(sweep), (2 * Math.PI) / arms);
    const count = Math.max(1, Math.min(most, Math.ceil(span / SHARP)));
    if (count === 1) return { angles: [to], persistence: 0 };
    // How many frames' worth of pictures a smooth blur would take.
    const short = span / count / SHARP;
    this.shift = short > 1 ? (this.shift + GOLDEN) % 1 : 0.5;
    const back = Math.sign(sweep) * span;
    return {
      angles: Array.from({ length: count }, (_, i) => to - (back * (i + this.shift)) / count),
      // Blending with this weight averages over about `short` frames.
      persistence: Math.min(MOST_KEPT, Math.max(0, (short - 1) / (short + 1))),
    };
  }
}
