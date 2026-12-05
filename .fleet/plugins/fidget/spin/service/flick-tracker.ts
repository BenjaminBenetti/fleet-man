/** How far back a flick is measured, in ms. */
const WINDOW = 100;

/** A hand that has not moved for this long, in ms, has stopped. */
const STALE = 70;

/** Less time than this, in ms, is too little to measure a speed by. */
const SHORTEST = 8;

/**
 * Measures how fast a hand turns the spinner, so that it can be let go with
 * that speed.
 *
 * ```
 *   moves:   ·  ·   · · ······│
 *                    ├────────┤  only the last 100 ms count
 *                             now
 * ```
 */
export class FlickTracker {
  // ===========================================
  // Fields
  // ===========================================

  private samples: { time: number; angle: number }[] = [];
  private travelled = 0;

  // ===========================================
  // Public methods
  // ===========================================

  /**
   * Starts anew, as the hand takes hold.
   *
   * @param now - The time, in ms.
   */
  reset(now: number): void {
    this.travelled = 0;
    this.samples = [{ time: now, angle: 0 }];
  }

  /**
   * Takes note of a move.
   *
   * @param delta - By how much the hand turned the spinner, in radians.
   * @param now - The time, in ms.
   */
  add(delta: number, now: number): void {
    this.travelled += delta;
    this.samples.push({ time: now, angle: this.travelled });
    while (this.samples.length > 2 && now - this.samples[0]!.time > WINDOW) this.samples.shift();
  }

  /**
   * The speed of the hand.
   *
   * @param now - The time, in ms.
   * @returns The speed in rad/s; 0 when the hand rests.
   */
  velocity(now: number): number {
    const recent = this.samples.filter((s) => now - s.time <= WINDOW);
    const first = recent[0];
    const last = recent[recent.length - 1];
    if (!first || !last || now - last.time > STALE) return 0;
    const span = last.time - first.time;
    return span < SHORTEST ? 0 : ((last.angle - first.angle) / span) * 1000;
  }
}
