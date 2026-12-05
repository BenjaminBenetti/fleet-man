import { lookAt, multiply, perspective, type Mat4 } from "../../render/math/mat4";
import { add, cross, normalize, scale, subtract, type Vec3 } from "../../render/math/vec3";

/** A line of sight: from a point, in a direction of length 1. */
export interface Ray {
  origin: Vec3;
  direction: Vec3;
}

/** A point of view, as two angles in radians. */
interface Pose {
  /** Around the vertical axis; 0 looks from the front. */
  yaw: number;
  /** Above the table; a quarter turn looks straight down. */
  pitch: number;
}

/** The usual point of view. */
const HOME: Pose = { yaw: 0.42, pitch: 0.92 };

/** How low and how high the eye can go. */
const PITCH = { least: 0.2, most: 1.5 };

/** The vertical field of view, in radians. */
const FOV = (32 * Math.PI) / 180;

/** Radians of orbit for a CSS pixel of drag. */
const DRAG = 0.0075;

/** How quickly it goes back to the usual point of view, in 1/s. */
const RETURN = 9;

const UP: Vec3 = [0, 1, 0];

/**
 * An eye that circles what it looks at, at the distance from which all of it
 * is in the picture.
 *
 * ```
 *              eye ●
 *                 ╱ ╲  field of view
 *       distance ╱   ╲
 *               ╱pitch╲
 *   ───────────●───────────  table
 *            focus    (yaw turns the eye around the vertical axis)
 * ```
 */
export class OrbitCamera {
  // ===========================================
  // Fields
  // ===========================================

  private pose: Pose = { ...HOME };
  private returning = false;
  private focus: Vec3 = [0, 0, 0];
  private radius = 50;

  // ===========================================
  // Public methods
  // ===========================================

  /**
   * Says what to look at.
   *
   * @param focus - Its middle.
   * @param radius - The radius of a ball around all of it.
   */
  frame(focus: Vec3, radius: number): void {
    this.focus = focus;
    this.radius = radius;
  }

  /**
   * Moves the eye around.
   *
   * @param dx - How far the pointer went to the right, in CSS pixels.
   * @param dy - How far it went down.
   */
  orbit(dx: number, dy: number): void {
    this.returning = false;
    this.pose = {
      yaw: this.pose.yaw - dx * DRAG,
      pitch: Math.max(PITCH.least, Math.min(PITCH.most, this.pose.pitch + dy * DRAG)),
    };
  }

  /** Starts going back to the usual point of view. */
  reset(): void {
    // Go the short way around.
    const turns = Math.round((this.pose.yaw - HOME.yaw) / (2 * Math.PI));
    this.pose = { ...this.pose, yaw: this.pose.yaw - turns * 2 * Math.PI };
    this.returning = true;
  }

  /**
   * Lets time pass.
   *
   * @param seconds - How much time.
   * @returns Whether the eye is still moving on its own.
   */
  update(seconds: number): boolean {
    if (!this.returning) return false;
    const ease = 1 - Math.exp(-RETURN * seconds);
    this.pose = {
      yaw: this.pose.yaw + (HOME.yaw - this.pose.yaw) * ease,
      pitch: this.pose.pitch + (HOME.pitch - this.pose.pitch) * ease,
    };
    if (Math.abs(this.pose.yaw - HOME.yaw) + Math.abs(this.pose.pitch - HOME.pitch) < 0.002) {
      this.pose = { ...HOME };
      this.returning = false;
    }
    return this.returning;
  }

  /**
   * Where the eye is.
   *
   * @param aspect - Width over height of the picture.
   * @returns Its position.
   */
  position(aspect: number): Vec3 {
    const { yaw, pitch } = this.pose;
    const direction: Vec3 = [Math.cos(pitch) * Math.sin(yaw), Math.sin(pitch), Math.cos(pitch) * Math.cos(yaw)];
    return add(this.focus, scale(direction, this.distance(aspect)));
  }

  /**
   * The matrix that takes the world to the picture.
   *
   * @param aspect - Width over height of the picture.
   * @returns Projection times view.
   */
  viewProjection(aspect: number): Mat4 {
    const distance = this.distance(aspect);
    const near = Math.max(1, distance - this.radius * 2);
    const far = distance + this.radius * 4;
    return multiply(perspective(FOV, aspect, near, far), lookAt(this.position(aspect), this.focus, UP));
  }

  /**
   * The line of sight through a point of the picture.
   *
   * @param x - The point, from -1 at the left edge to 1 at the right.
   * @param y - The point, from -1 at the lower edge to 1 at the upper.
   * @param aspect - Width over height of the picture.
   * @returns The ray from the eye through that point.
   */
  ray(x: number, y: number, aspect: number): Ray {
    const origin = this.position(aspect);
    const forward = normalize(subtract(this.focus, origin));
    const right = normalize(cross(forward, UP));
    const above = cross(right, forward);
    const reach = Math.tan(FOV / 2);
    const direction = normalize(add(forward, add(scale(right, x * reach * aspect), scale(above, y * reach))));
    return { origin, direction };
  }

  // ===========================================
  // Private methods
  // ===========================================

  /**
   * How far the eye has to be for everything to fit in the picture.
   *
   * @param aspect - Width over height of the picture.
   * @returns The distance from the focus.
   */
  private distance(aspect: number): number {
    const halfVertical = FOV / 2;
    const halfHorizontal = Math.atan(Math.tan(halfVertical) * aspect);
    return this.radius / Math.sin(Math.min(halfVertical, halfHorizontal));
  }
}
