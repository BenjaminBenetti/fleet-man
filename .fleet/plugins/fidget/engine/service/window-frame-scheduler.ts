import type { FrameScheduler } from "../model/frame-scheduler";

/** Frames of a browser window, at the pace of its screen. */
export class WindowFrameScheduler implements FrameScheduler {
  // ===========================================
  // Fields
  // ===========================================

  private readonly window: Window;
  private handle: number | undefined;

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param window - The window whose frames to take: the one the picture is in.
   */
  constructor(window: Window) {
    this.window = window;
  }

  // ===========================================
  // FrameScheduler
  // ===========================================

  /** @inheritdoc */
  now(): number {
    return this.window.performance.now();
  }

  /** @inheritdoc */
  request(frame: () => void): void {
    if (this.handle !== undefined) return;
    this.handle = this.window.requestAnimationFrame(() => {
      this.handle = undefined;
      frame();
    });
  }

  /** @inheritdoc */
  cancel(): void {
    if (this.handle === undefined) return;
    this.window.cancelAnimationFrame(this.handle);
    this.handle = undefined;
  }
}
