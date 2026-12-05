/**
 * What slows a spinner down. Its speed `ω` (rad/s) falls by
 * `coulomb + viscous·ω + drag·ω²` every second.
 */
export interface FrictionModel {
  /** The bearing's dry friction, which finally stops it; rad/s². */
  coulomb: number;
  /** The bearing's grease, which matters at middling speeds; 1/s. */
  viscous: number;
  /** The air, which matters at high speeds; 1/rad. */
  drag: number;
}

/** A good bearing: a hard push keeps it turning for about a minute. */
export const BEARING_FRICTION: FrictionModel = { coulomb: 0.25, viscous: 0.035, drag: 0.00012 };

/** The fastest a spinner turns, in rad/s: 3000 turns per minute. */
export const MAX_SPEED = 2 * Math.PI * 50;

/** How fast a finger on it slows it down, in rad/s². */
const BRAKE = 700;

/** The longest time one step of the simulation covers, in seconds. */
const STEP = 1 / 240;

/**
 * A wheel on a bearing: an angle and a speed, and the friction that eats the
 * speed.
 *
 * ```
 *           release(v)                     speed reaches 0
 *   held ──────────────► turning freely ────────────────────► at rest
 *     ▲                        │  ▲                               │
 *     └────────────────────────┘  └──────── push(v) ──────────────┘
 *              hold()
 * ```
 */
export class SpinPhysics {
  // ===========================================
  // Fields
  // ===========================================

  private readonly friction: FrictionModel;
  private angleNow = 0;
  private velocityNow = 0;
  private heldNow = false;
  private brakingNow = false;

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param friction - What slows it down.
   */
  constructor(friction: FrictionModel = BEARING_FRICTION) {
    this.friction = friction;
  }

  // ===========================================
  // State
  // ===========================================

  /** The angle it is turned by, in radians; it grows without wrapping around. */
  get angle(): number {
    return this.angleNow;
  }

  /** Its speed in rad/s; positive is counter-clockwise seen from above. */
  get velocity(): number {
    return this.velocityNow;
  }

  /** Whether something has hold of it, so that it does not turn on its own. */
  get held(): boolean {
    return this.heldNow;
  }

  /** Whether it is being slowed down by more than its own friction. */
  get braking(): boolean {
    return this.brakingNow;
  }

  // ===========================================
  // Public methods
  // ===========================================

  /** Takes hold of it: it stops and only turns by {@link turn}. */
  hold(): void {
    this.heldNow = true;
    this.velocityNow = 0;
  }

  /**
   * Turns it by hand.
   *
   * @param delta - By how much, in radians.
   */
  turn(delta: number): void {
    this.angleNow += delta;
  }

  /**
   * Lets go of it.
   *
   * @param velocity - The speed it is let go with, in rad/s.
   */
  release(velocity: number): void {
    this.heldNow = false;
    this.velocityNow = limit(velocity);
  }

  /**
   * Gives it a push.
   *
   * @param delta - How much speed to add, in rad/s.
   */
  push(delta: number): void {
    if (!this.heldNow) this.velocityNow = limit(this.velocityNow + delta);
  }

  /**
   * Puts a finger on it, or takes it off.
   *
   * @param on - Whether to brake.
   */
  brake(on: boolean): void {
    this.brakingNow = on;
  }

  /**
   * Lets time pass.
   *
   * @param seconds - How much time.
   * @returns By how much it turned, in radians.
   */
  step(seconds: number): number {
    if (this.heldNow) return 0;
    const start = this.angleNow;
    let left = seconds;
    while (left > 0 && this.velocityNow !== 0) {
      const dt = Math.min(left, STEP);
      const direction = Math.sign(this.velocityNow);
      const speed = Math.abs(this.velocityNow);
      const slowing = this.friction.coulomb + this.friction.viscous * speed + this.friction.drag * speed * speed + (this.brakingNow ? BRAKE : 0);
      const after = speed - slowing * dt;
      if (after <= 0) {
        // It comes to rest within this step.
        this.angleNow += (direction * speed * speed) / (2 * slowing);
        this.velocityNow = 0;
        break;
      }
      this.angleNow += direction * ((speed + after) / 2) * dt;
      this.velocityNow = direction * after;
      left -= dt;
    }
    return this.angleNow - start;
  }
}

/**
 * Keeps a speed within what a spinner can do.
 *
 * @param velocity - A speed in rad/s.
 * @returns The same, or the limit of its direction.
 */
function limit(velocity: number): number {
  return Math.max(-MAX_SPEED, Math.min(MAX_SPEED, velocity));
}
