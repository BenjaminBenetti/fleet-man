import { Callout } from "fleet";

/** What {@link SpinnerStage} is given. */
interface SpinnerStageProps {
  /**
   * The canvas is there, or gone.
   *
   * @param canvas - The element to draw on; null once it is gone.
   */
  onCanvas: (canvas: HTMLCanvasElement | null) => void;
  /** Why there is no picture, when there is none. */
  failure: string | undefined;
  /** Whether to tell the user how to play. */
  hint: boolean;
}

/**
 * Where the spinner is shown: the canvas it is drawn on, or the reason why
 * it cannot be.
 *
 * @param props - What to do with the canvas, and what to show beside it.
 * @returns The stage.
 */
export function SpinnerStage({ onCanvas, failure, hint }: SpinnerStageProps) {
  if (failure) {
    return (
      <div className="fidget-stage is-broken">
        <Callout tone="warning" title="The spinner cannot be drawn">{failure}</Callout>
      </div>
    );
  }
  return (
    <div className="fidget-stage">
      <canvas
        ref={onCanvas}
        className="fidget-canvas"
        tabIndex={0}
        role="img"
        aria-label="A fidget spinner. Drag an arm and let go to spin it, or use the left and right arrow keys; hold space to slow it down."
      />
      {hint && <div className="fidget-hint">Drag an arm and let go</div>}
    </div>
  );
}
