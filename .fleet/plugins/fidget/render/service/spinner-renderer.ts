import type { SpinnerGeometry } from "../../spinner/service/spinner-geometry-factory";
import type { RenderFrame } from "../model/render-frame";

/** Draws the spinner. */
export interface SpinnerRenderer {
  /**
   * Says what shape to draw from now on.
   *
   * @param geometry - The spinner's meshes.
   */
  setGeometry(geometry: SpinnerGeometry): void;

  /**
   * Says how large the picture is.
   *
   * @param width - Its width in device pixels.
   * @param height - Its height in device pixels.
   */
  resize(width: number, height: number): void;

  /**
   * Draws a frame.
   *
   * @param frame - What to draw and from where.
   */
  render(frame: RenderFrame): void;

  /** Gives back all that it holds. It cannot be used afterwards. */
  dispose(): void;
}
