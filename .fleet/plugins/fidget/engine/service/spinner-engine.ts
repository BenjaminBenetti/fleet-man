import type { SpinActions, SpinControls, ViewControls } from "../../interaction/model/controls";
import type { Appearance, ShadowShape } from "../../render/model/render-frame";
import type { SpinnerRenderer } from "../../render/service/spinner-renderer";
import type { SpinRecords, SpinTelemetry } from "../../spin/model/spin-records";
import type { SpinSimulation } from "../../spin/service/spin-simulation";
import { outerRadius, rideHeight, type SpinnerDesign } from "../../spinner/model/spinner-design";
import { buildSpinnerGeometry } from "../../spinner/service/spinner-geometry-factory";
import type { PickTarget } from "../../view/service/camera-picker";
import { MotionSampler } from "../../view/service/motion-sampler";
import type { OrbitCamera } from "../../view/service/orbit-camera";
import { SampleBudget } from "../../view/service/sample-budget";
import type { FrameScheduler } from "../model/frame-scheduler";

/** What the engine is made of. */
export interface EngineParts {
  renderer: SpinnerRenderer;
  simulation: SpinSimulation;
  camera: OrbitCamera;
  scheduler: FrameScheduler;
}

/** Who hears from the engine. */
export interface EngineListener {
  /**
   * The spinner does something else than it was last told.
   *
   * @param telemetry - What it does now.
   */
  telemetry(telemetry: SpinTelemetry): void;

  /**
   * Something happened that is worth keeping.
   *
   * @param news - The best of, and the turns made in, the time since the last call.
   */
  records(news: SpinRecords): void;
}

/** Frames further apart than this, in seconds, mean the pane was out of sight. */
const AWAY = 0.25;

/** How often the readout is told, in ms. */
const TELL_EVERY = 100;

/** How much room to leave around the spinner, as a share of its radius. */
const MARGIN = 1.14;

/** How much of the table the shadow may fall on, as a share of the spinner's radius. */
const SHADOW_REACH = 2.2;

/**
 * Keeps the picture in step with the spinner: every frame it lets time pass,
 * draws, and tells the readout. It asks for frames only while something
 * moves, so a spinner at rest costs nothing.
 *
 * ```
 *   pointer ─► SpinControls ─┐                 ┌─► renderer (the picture)
 *   buttons ─► SpinActions ──┼─► SpinnerEngine ┼─► listener (readout, records)
 *   drag    ─► ViewControls ─┘     │  ▲        │
 *                                  ▼  │ frame
 *                               scheduler
 * ```
 */
export class SpinnerEngine implements SpinControls, SpinActions, ViewControls {
  // ===========================================
  // Fields
  // ===========================================

  private readonly renderer: SpinnerRenderer;
  private readonly simulation: SpinSimulation;
  private readonly camera: OrbitCamera;
  private readonly scheduler: FrameScheduler;
  private readonly listener: EngineListener;
  private readonly sampler = new MotionSampler();
  private readonly budget = new SampleBudget();
  private design: SpinnerDesign | undefined;
  private appearance: Appearance | undefined;
  private width = 0;
  private height = 0;
  private visible = true;
  private disposed = false;
  /** When the last frame of a run of frames was, in ms; undefined at rest. */
  private lastFrame: number | undefined;
  /** Whether the last picture drawn showed the scene as it still is, but for the rotor. */
  private steady = false;
  private told: SpinTelemetry | undefined;
  private toldAt = 0;

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param parts - What it is made of.
   * @param listener - Who hears from it.
   */
  constructor(parts: EngineParts, listener: EngineListener) {
    this.renderer = parts.renderer;
    this.simulation = parts.simulation;
    this.camera = parts.camera;
    this.scheduler = parts.scheduler;
    this.listener = listener;
  }

  // ===========================================
  // Configuration
  // ===========================================

  /**
   * Says which spinner to show.
   *
   * @param design - The spinner.
   */
  setDesign(design: SpinnerDesign): void {
    this.design = design;
    this.renderer.setGeometry(buildSpinnerGeometry(design));
    this.camera.frame([0, rideHeight(design), 0], outerRadius(design) * MARGIN);
    this.redraw();
  }

  /**
   * Says how the picture looks.
   *
   * @param appearance - Its colours and light.
   */
  setAppearance(appearance: Appearance): void {
    this.appearance = appearance;
    this.redraw();
  }

  /**
   * Says how large the picture is.
   *
   * @param width - Its width in device pixels.
   * @param height - Its height in device pixels.
   */
  resize(width: number, height: number): void {
    this.width = width;
    this.height = height;
    this.renderer.resize(width, height);
    // A canvas that changes size is emptied: fill it again right away, before
    // the screen shows it, rather than a frame later.
    this.redraw();
  }

  /**
   * Says whether the picture can be seen. Out of sight nothing is drawn, and
   * the time that passed is made up for on return.
   *
   * @param visible - Whether it can be seen.
   */
  setVisible(visible: boolean): void {
    this.visible = visible;
    if (visible) this.invalidate();
    else this.scheduler.cancel();
  }

  /**
   * What of the spinner a pointer can touch.
   *
   * @returns Its measures, in mm.
   */
  pickTarget(): PickTarget {
    const design = this.design;
    if (!design) return { faceHeight: 0, hubRadius: 0, reach: 0 };
    return { faceHeight: rideHeight(design) + design.thickness / 2, hubRadius: design.cap.radius, reach: outerRadius(design) + 2 };
  }

  /** Stops everything and gives back what it holds. */
  dispose(): void {
    this.disposed = true;
    this.scheduler.cancel();
    this.handOnRecords(true);
    this.renderer.dispose();
  }

  // ===========================================
  // SpinControls
  // ===========================================

  /** @inheritdoc */
  grab(): void {
    this.simulation.grab();
    this.invalidate();
  }

  /** @inheritdoc */
  drag(delta: number): void {
    this.simulation.drag(delta);
    this.invalidate();
  }

  /** @inheritdoc */
  release(): void {
    this.simulation.release();
    this.invalidate();
  }

  /** @inheritdoc */
  brake(on: boolean): void {
    this.simulation.brake(on);
    this.invalidate();
  }

  /** @inheritdoc */
  nudge(delta: number): void {
    this.simulation.nudge(delta);
    this.invalidate();
  }

  // ===========================================
  // SpinActions
  // ===========================================

  /** @inheritdoc */
  flick(): void {
    this.simulation.flick();
    this.invalidate();
  }

  /** @inheritdoc */
  halt(): void {
    this.simulation.halt();
    this.invalidate();
  }

  // ===========================================
  // ViewControls
  // ===========================================

  /** @inheritdoc */
  orbit(dx: number, dy: number): void {
    this.camera.orbit(dx, dy);
    this.steady = false;
    this.invalidate();
  }

  /** @inheritdoc */
  resetView(): void {
    this.camera.reset();
    this.steady = false;
    this.invalidate();
  }

  // ===========================================
  // The frame loop
  // ===========================================

  /**
   * Draws the picture as it is now, at once and without letting time pass:
   * for when more than the rotor changed.
   */
  private redraw(): void {
    this.steady = false;
    if (this.visible && !this.disposed) this.draw(0, 0);
  }

  /** Asks for a frame, as something changed that the picture has to show. */
  private invalidate(): void {
    if (this.visible && !this.disposed) this.scheduler.request(this.frame);
  }

  /** Lets the time since the last frame pass, draws, and goes on while anything moves. */
  private readonly frame = (): void => {
    if (!this.visible || this.disposed) return;
    const now = this.scheduler.now();
    const elapsed = this.lastFrame === undefined ? 0 : Math.max(0, (now - this.lastFrame) / 1000);
    const away = elapsed > AWAY;
    const turned = this.simulation.advance(elapsed);
    const cameraMoves = this.camera.update(away ? 0 : elapsed);
    if (cameraMoves) this.steady = false;
    // What it did out of sight is not this frame's blur.
    this.draw(away ? 0 : turned, elapsed);
    this.tell(now);
    const active = this.simulation.active || cameraMoves;
    this.handOnRecords(!active);
    this.lastFrame = active ? now : undefined;
    if (active) this.scheduler.request(this.frame);
  };

  /**
   * Draws the picture.
   *
   * @param turned - By how much the rotor turned since the last picture, in radians.
   * @param elapsed - How long ago that was, in seconds.
   */
  private draw(turned: number, elapsed: number): void {
    const { design, appearance } = this;
    if (!design || !appearance || this.width === 0 || this.height === 0) return;
    const angle = this.simulation.angle;
    const { angles, persistence } = this.sampler.sample(angle - turned, angle, design.arms, this.budget.limit);
    if (angles.length > 1) this.budget.observe(elapsed * 1000);
    const aspect = this.width / this.height;
    this.renderer.render({
      viewProjection: this.camera.viewProjection(aspect),
      eye: this.camera.position(aspect),
      rotorAngles: angles.map(wrap),
      // Only the rotor's blur may be carried over from the frame before.
      persistence: this.steady ? persistence : 0,
      lift: rideHeight(design),
      appearance,
      shadow: shadowOf(design),
    });
    this.steady = true;
  }

  /**
   * Tells the readout what the spinner does, when that changed and not too often.
   *
   * @param now - The time, in ms.
   */
  private tell(now: number): void {
    const telemetry = this.simulation.telemetry();
    const changed = !this.told || telemetry.held !== this.told.held || telemetry.spinning !== this.told.spinning;
    const moved = this.told !== undefined && Math.round(telemetry.rpm) !== Math.round(this.told.rpm);
    if (!changed && !(moved && now - this.toldAt >= TELL_EVERY) && !(moved && telemetry.rpm === 0)) return;
    this.told = telemetry;
    this.toldAt = now;
    this.listener.telemetry(telemetry);
  }

  /**
   * Passes on what is worth keeping.
   *
   * @param force - Now; otherwise only every few seconds.
   */
  private handOnRecords(force: boolean): void {
    const news = this.simulation.handOnRecords(force);
    if (news) this.listener.records(news);
  }
}

/**
 * An angle within one turn, which a 32-bit float still tells apart finely.
 *
 * @param angle - Any angle, in radians.
 * @returns The same direction, from 0 to 2π.
 */
function wrap(angle: number): number {
  const turn = 2 * Math.PI;
  return ((angle % turn) + turn) % turn;
}

/**
 * The measures the shadow is drawn from.
 *
 * @param design - The spinner.
 * @returns Its shadow's shape.
 */
function shadowOf(design: SpinnerDesign): ShadowShape {
  return {
    arms: design.arms,
    lobeDistance: design.lobeDistance,
    lobeRadius: design.lobeRadius,
    waistRadius: design.waistRadius,
    boreRadius: design.bearing.boreRadius,
    extent: outerRadius(design) * SHADOW_REACH,
  };
}
