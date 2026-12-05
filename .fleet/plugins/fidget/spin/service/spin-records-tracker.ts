import { rpmOf, type SpinRecords } from "../model/spin-records";

/** Slower than this, in rad/s, it is not really spinning any more. */
const CRAWL = 0.5;

/** How often what happened is handed on while it spins, in seconds. */
const HAND_ON_EVERY = 4;

/**
 * Watches the spinner and keeps count of what is worth remembering: how fast,
 * how long and how many turns.
 */
export class SpinRecordsTracker {
  // ===========================================
  // Fields
  // ===========================================

  private topRpm = 0;
  private longestMs = 0;
  private turns = 0;
  /** How long the run that is going on has lasted, in ms. */
  private runMs = 0;
  private sinceHandOn = 0;

  // ===========================================
  // Public methods
  // ===========================================

  /** A new push was given: the run that counts for "longest" starts again. */
  runStarted(): void {
    this.runMs = 0;
  }

  /**
   * Takes note of a stretch of time.
   *
   * @param turned - By how much it turned in that time, in radians.
   * @param velocity - Its speed at the end, in rad/s.
   * @param free - Whether it turned on its own, with no hand on it.
   * @param seconds - How long the stretch was.
   */
  observe(turned: number, velocity: number, free: boolean, seconds: number): void {
    this.turns += Math.abs(turned) / (2 * Math.PI);
    this.sinceHandOn += seconds;
    if (!free || Math.abs(velocity) < CRAWL) return;
    this.topRpm = Math.max(this.topRpm, rpmOf(velocity));
    this.runMs += seconds * 1000;
    this.longestMs = Math.max(this.longestMs, this.runMs);
  }

  /**
   * Hands on what happened since the last time, if it is time to.
   *
   * @param force - Hand on now, whatever the time; for when it comes to rest.
   * @returns What happened, or nothing when there is nothing new or it is too soon.
   */
  handOn(force: boolean): SpinRecords | undefined {
    if (!force && this.sinceHandOn < HAND_ON_EVERY) return undefined;
    this.sinceHandOn = 0;
    if (this.turns < 0.01) return undefined;
    const news = { topRpm: this.topRpm, longestMs: this.longestMs, turns: this.turns };
    this.turns = 0;
    return news;
  }
}
