import type { SpinControls } from "../../interaction/model/controls";
import type { Clock } from "../model/clock";
import { rpmOf, type SpinRecords, type SpinTelemetry } from "../model/spin-records";
import { FlickTracker } from "./flick-tracker";
import { SpinPhysics } from "./spin-physics";
import { SpinRecordsTracker } from "./spin-records-tracker";

/** The speed range of a push by the "Spin" button, in rad/s. */
const FLICK = { least: 110, most: 190 };

/** The longest stretch that is looked at in one piece, in seconds. */
const CHUNK = 0.05;

/** The longest time that is made up for after the pane was out of sight, in seconds. */
const LONGEST_CATCH_UP = 900;

/**
 * The spinner as a thing to play with: the wheel, the hand on it and the
 * records it sets.
 *
 * ```
 *   pointer, keys, buttons                     the frame loop
 *            │ SpinControls                          │ advance(seconds)
 *            ▼                                       ▼
 *   ┌──────────────────────── SpinSimulation ────────────────────────┐
 *   │  FlickTracker ──speed of the hand──► SpinPhysics ──► records   │
 *   └────────────────────────────────────────────────────────────────┘
 * ```
 */
export class SpinSimulation implements SpinControls {
  // ===========================================
  // Fields
  // ===========================================

  private readonly clock: Clock;
  private readonly physics: SpinPhysics;
  private readonly tracker: FlickTracker;
  private readonly records: SpinRecordsTracker;
  /** A finger is on the hub. */
  private pressing = false;
  /** It was told to stop, and has not yet. */
  private stopping = false;
  /** What the hand turned it by since time last passed, in radians. */
  private dragged = 0;
  /** The way it last turned: 1 counter-clockwise, -1 clockwise. */
  private direction = -1;

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param clock - Tells the time, for measuring the hand's speed.
   * @param physics - The wheel.
   * @param tracker - Measures the hand's speed.
   * @param records - Keeps count of what is worth remembering.
   */
  constructor(clock: Clock, physics = new SpinPhysics(), tracker = new FlickTracker(), records = new SpinRecordsTracker()) {
    this.clock = clock;
    this.physics = physics;
    this.tracker = tracker;
    this.records = records;
  }

  // ===========================================
  // State
  // ===========================================

  /** The angle the rotor is turned by, in radians; it grows without wrapping around. */
  get angle(): number {
    return this.physics.angle;
  }

  /** Whether there is anything going on that a picture has to follow. */
  get active(): boolean {
    return this.physics.held || this.physics.velocity !== 0;
  }

  /**
   * What it is doing, for a readout.
   *
   * @returns Its speed and whether it is held or spinning.
   */
  telemetry(): SpinTelemetry {
    const held = this.physics.held;
    const velocity = held ? this.tracker.velocity(this.clock.now()) : this.physics.velocity;
    return { rpm: rpmOf(velocity), held, spinning: !held && velocity !== 0 };
  }

  // ===========================================
  // SpinControls
  // ===========================================

  /** @inheritdoc */
  grab(): void {
    this.stopping = false;
    this.physics.hold();
    this.tracker.reset(this.clock.now());
  }

  /** @inheritdoc */
  drag(delta: number): void {
    if (!this.physics.held) return;
    this.physics.turn(delta);
    this.dragged += delta;
    this.tracker.add(delta, this.clock.now());
  }

  /** @inheritdoc */
  release(): void {
    if (!this.physics.held) return;
    this.physics.release(this.tracker.velocity(this.clock.now()));
    this.pushed();
  }

  /** @inheritdoc */
  brake(on: boolean): void {
    this.pressing = on;
    this.physics.brake(this.pressing || this.stopping);
  }

  /** @inheritdoc */
  nudge(delta: number): void {
    this.stopping = false;
    this.physics.brake(this.pressing);
    this.physics.push(delta);
    this.pushed();
  }

  // ===========================================
  // Public methods
  // ===========================================

  /** Gives it a good push, the way it turns or last turned. */
  flick(): void {
    this.nudge(this.direction * (FLICK.least + Math.random() * (FLICK.most - FLICK.least)));
  }

  /** Slows it down until it is at rest. */
  halt(): void {
    if (this.physics.velocity === 0) return;
    this.stopping = true;
    this.physics.brake(true);
  }

  /**
   * Lets time pass.
   *
   * @param seconds - How much time; after a long while out of sight, as much as passed.
   * @returns By how much the rotor turned, in radians.
   */
  advance(seconds: number): number {
    const start = this.physics.angle - this.dragged;
    let left = Math.min(seconds, LONGEST_CATCH_UP);
    do {
      const chunk = Math.min(left, CHUNK);
      const turned = this.physics.step(chunk) + this.dragged;
      this.dragged = 0;
      this.records.observe(turned, this.physics.velocity, !this.physics.held, chunk);
      left -= chunk;
    } while (left > 0 && this.physics.velocity !== 0);
    if (this.stopping && this.physics.velocity === 0) {
      this.stopping = false;
      this.physics.brake(this.pressing);
    }
    return this.physics.angle - start;
  }

  /**
   * Hands on what happened since the last time, for keeping.
   *
   * @param force - Hand on now; otherwise only every few seconds.
   * @returns What happened, or nothing.
   */
  handOnRecords(force: boolean): SpinRecords | undefined {
    return this.records.handOn(force);
  }

  // ===========================================
  // Private methods
  // ===========================================

  /** Takes note that the rotor was just given speed. */
  private pushed(): void {
    if (this.physics.velocity !== 0) this.direction = Math.sign(this.physics.velocity);
    this.records.runStarted();
  }
}
