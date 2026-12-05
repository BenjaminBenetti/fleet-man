import type { Clock } from "../../spin/model/clock";

/** Asks for frames: calls back when the screen is about to be drawn. */
export interface FrameScheduler extends Clock {
  /**
   * Asks for the next frame. Asking again before it came changes nothing.
   *
   * @param frame - What to run then.
   */
  request(frame: () => void): void;

  /** Takes back a frame that was asked for and has not come. */
  cancel(): void;
}
