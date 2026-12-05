/** The fewest and the most pictures a frame's blur is made of. */
const RANGE = { least: 6, most: 24 };

/** How many frames are looked at before deciding. */
const WINDOW = 30;

/** A frame that took this many times the usual is a late one. */
const LATE = 1.5;

/** More late frames than this in a window is too many. */
const TOO_MANY = 8;

/** Up to this many late frames in a window can have other reasons. */
const FEW = 1;

/** After this many windows with few late frames, more can be afforded. */
const STEADY = 2;

/**
 * Decides how many pictures a frame's motion blur may be made of, by whether
 * the machine keeps up: fewer when frames come late, more again when all is
 * well. Few pictures still make a smooth blur, as frames are blended; it
 * only takes a moment longer to settle.
 */
export class SampleBudget {
  // ===========================================
  // Fields
  // ===========================================

  private limitNow = 16;
  /** The shortest time between two frames so far, in ms: the screen's own pace. */
  private pace = Infinity;
  private frames = 0;
  private late = 0;
  private steadyWindows = 0;

  // ===========================================
  // State
  // ===========================================

  /** The most pictures a frame may be made of now. */
  get limit(): number {
    return this.limitNow;
  }

  // ===========================================
  // Public methods
  // ===========================================

  /**
   * Takes note of a frame that was blurred.
   *
   * @param interval - The time since the frame before it, in ms.
   */
  observe(interval: number): void {
    if (interval <= 0 || interval > 250) return;
    this.pace = Math.min(this.pace, interval);
    this.frames++;
    if (interval > this.pace * LATE) this.late++;
    if (this.frames < WINDOW) return;
    if (this.late > TOO_MANY) {
      this.limitNow = Math.max(RANGE.least, Math.floor(this.limitNow * 0.7));
      this.steadyWindows = 0;
    } else if (this.late <= FEW && ++this.steadyWindows >= STEADY) {
      this.limitNow = Math.min(RANGE.most, this.limitNow + 2);
      this.steadyWindows = 0;
    }
    this.frames = 0;
    this.late = 0;
  }
}
