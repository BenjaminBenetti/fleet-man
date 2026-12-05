import type { Pick, SpinnerPicker } from "../../interaction/model/controls";
import type { OrbitCamera } from "./orbit-camera";

/** A rectangle of the window, in CSS pixels. */
export interface ViewRect {
  left: number;
  top: number;
  width: number;
  height: number;
}

/** What of the spinner can be touched, in mm. */
export interface PickTarget {
  /** The height of its upper face above the table. */
  faceHeight: number;
  /** The radius of the cap in its middle. */
  hubRadius: number;
  /** How far its arms reach. */
  reach: number;
}

/**
 * Finds what a pointer is over by following its line of sight down to the
 * spinner's upper face.
 *
 * ```
 *        eye ●
 *             ╲  the pointer's ray
 *              ╲
 *   ────────────✕─────────  upper face: where is ✕ around the axis?
 * ```
 */
export class CameraPicker implements SpinnerPicker {
  // ===========================================
  // Fields
  // ===========================================

  private readonly camera: OrbitCamera;
  private readonly rect: () => ViewRect;
  private readonly target: () => PickTarget;

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param camera - The eye that looks at the spinner.
   * @param rect - Where the picture is in the window, now.
   * @param target - What of the spinner can be touched, now.
   */
  constructor(camera: OrbitCamera, rect: () => ViewRect, target: () => PickTarget) {
    this.camera = camera;
    this.rect = rect;
    this.target = target;
  }

  // ===========================================
  // SpinnerPicker
  // ===========================================

  /** @inheritdoc */
  pick(clientX: number, clientY: number): Pick {
    const rect = this.rect();
    if (rect.width <= 0 || rect.height <= 0) return { zone: "outside" };
    const x = ((clientX - rect.left) / rect.width) * 2 - 1;
    const y = 1 - ((clientY - rect.top) / rect.height) * 2;
    const { origin, direction } = this.camera.ray(x, y, rect.width / rect.height);
    const target = this.target();
    // A ray that does not go down never meets the face.
    if (direction[1] > -1e-4) return { zone: "outside" };
    const t = (target.faceHeight - origin[1]) / direction[1];
    // Seen from above, world -z is the ground plan's y.
    const px = origin[0] + direction[0] * t;
    const py = -(origin[2] + direction[2] * t);
    const radius = Math.hypot(px, py);
    const zone = radius <= target.hubRadius ? "hub" : radius <= target.reach ? "rotor" : "outside";
    return { zone, angle: Math.atan2(py, px), radius };
  }
}
