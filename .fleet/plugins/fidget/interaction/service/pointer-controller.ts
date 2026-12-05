import type { PickZone, SpinControls, SpinnerPicker, ViewControls } from "../model/controls";

/** What the pointer that is down is doing. */
type Mode = "idle" | "spin" | "brake" | "orbit";

/** Speed that a pixel of scrolling adds, in rad/s. */
const WHEEL_PUSH = 0.11;

/** Speed that an arrow key adds, in rad/s. */
const KEY_PUSH = 14;

/** Closer to the axis than this, in mm, a hand cannot turn the rotor. */
const DEAD_ZONE = 5;

/** CSS pixels of a wheel's "line" and "page". */
const WHEEL_UNIT = [1, 16, 400] as const;

/**
 * Turns what the user does on the picture into what happens to the spinner.
 *
 * ```
 *   pointer down on …   then dragging …                letting go …
 *   ─────────────────   ─────────────────────────────   ─────────────────
 *   an arm              turns the rotor with the hand   flicks it
 *   the cap             slows the rotor down            lets it turn again
 *   the table           moves the eye around            –
 *
 *   wheel, ← →          push the rotor        space     slows it down
 *   double click on the table                           the usual view again
 * ```
 */
export class PointerController {
  // ===========================================
  // Fields
  // ===========================================

  private readonly element: HTMLElement;
  private readonly spin: SpinControls;
  private readonly view: ViewControls;
  private readonly picker: SpinnerPicker;
  private readonly stop = new AbortController();
  private mode: Mode = "idle";
  private pointer: number | undefined;
  /** Where around the axis the hand last was, in radians. */
  private lastAngle: number | undefined;
  private last = { x: 0, y: 0 };

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param element - The picture's element; it is listened on until {@link dispose}.
   * @param spin - What a hand does to the spinner.
   * @param view - How the user looks at it.
   * @param picker - Tells what a pointer is over.
   */
  constructor(element: HTMLElement, spin: SpinControls, view: ViewControls, picker: SpinnerPicker) {
    this.element = element;
    this.spin = spin;
    this.view = view;
    this.picker = picker;
    const on = { signal: this.stop.signal };
    element.addEventListener("pointerdown", this.onDown, on);
    element.addEventListener("pointermove", this.onMove, on);
    element.addEventListener("pointerup", this.onUp, on);
    element.addEventListener("pointercancel", this.onUp, on);
    element.addEventListener("lostpointercapture", this.onUp, on);
    element.addEventListener("pointerleave", this.onLeave, on);
    element.addEventListener("dblclick", this.onDoubleClick, on);
    element.addEventListener("keydown", this.onKeyDown, on);
    element.addEventListener("keyup", this.onKeyUp, on);
    element.addEventListener("blur", this.onBlur, on);
    // A wheel listener may only stop the page from scrolling when it says so.
    element.addEventListener("wheel", this.onWheel, { ...on, passive: false });
    this.show("outside");
  }

  // ===========================================
  // Public methods
  // ===========================================

  /** Stops listening, and lets go of what is held. */
  dispose(): void {
    this.stop.abort();
    this.end();
  }

  // ===========================================
  // Pointer
  // ===========================================

  /**
   * A button went down: take hold of what is under the pointer.
   *
   * @param event - The pointer's event.
   */
  private readonly onDown = (event: PointerEvent): void => {
    if (event.button !== 0 || this.mode !== "idle") return;
    event.preventDefault();
    this.element.focus({ preventScroll: true });
    this.capture(event.pointerId);
    this.pointer = event.pointerId;
    this.last = { x: event.clientX, y: event.clientY };
    const pick = this.picker.pick(event.clientX, event.clientY);
    if (pick.zone === "rotor") {
      this.mode = "spin";
      this.lastAngle = pick.angle;
      this.spin.grab();
    } else if (pick.zone === "hub") {
      this.mode = "brake";
      this.spin.brake(true);
    } else {
      this.mode = "orbit";
    }
    this.show(pick.zone);
  };

  /**
   * The pointer moved: turn the rotor or the eye with it, or just say what it
   * is over.
   *
   * @param event - The pointer's event.
   */
  private readonly onMove = (event: PointerEvent): void => {
    if (this.mode === "idle") {
      this.show(this.picker.pick(event.clientX, event.clientY).zone);
      return;
    }
    if (event.pointerId !== this.pointer) return;
    if (this.mode === "spin") this.turnTo(event.clientX, event.clientY);
    if (this.mode === "orbit") this.view.orbit(event.clientX - this.last.x, event.clientY - this.last.y);
    this.last = { x: event.clientX, y: event.clientY };
  };

  /**
   * The button came up, or the pointer was taken away: let go.
   *
   * @param event - The pointer's event.
   */
  private readonly onUp = (event: PointerEvent): void => {
    if (event.pointerId !== this.pointer) return;
    if (this.element.hasPointerCapture(event.pointerId)) this.element.releasePointerCapture(event.pointerId);
    this.end();
    this.show(this.picker.pick(event.clientX, event.clientY).zone);
  };

  /** The pointer left the picture: it is over nothing. */
  private readonly onLeave = (): void => {
    if (this.mode === "idle") this.show("outside");
  };

  /**
   * A double click on the table: back to the usual view.
   *
   * @param event - The mouse's event.
   */
  private readonly onDoubleClick = (event: MouseEvent): void => {
    if (this.picker.pick(event.clientX, event.clientY).zone === "outside") this.view.resetView();
  };

  /**
   * The wheel turned: push the rotor.
   *
   * @param event - The wheel's event.
   */
  private readonly onWheel = (event: WheelEvent): void => {
    event.preventDefault();
    const pixels = (event.deltaY + event.deltaX) * (WHEEL_UNIT[event.deltaMode] ?? 1);
    this.spin.nudge(-pixels * WHEEL_PUSH);
  };

  // ===========================================
  // Keyboard
  // ===========================================

  /**
   * A key went down: arrows push, space brakes.
   *
   * @param event - The key's event.
   */
  private readonly onKeyDown = (event: KeyboardEvent): void => {
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    if (event.key === "ArrowLeft") this.spin.nudge(KEY_PUSH);
    else if (event.key === "ArrowRight") this.spin.nudge(-KEY_PUSH);
    else if (event.key === " ") this.spin.brake(true);
    else return;
    event.preventDefault();
  };

  /**
   * A key came up: space no longer brakes.
   *
   * @param event - The key's event.
   */
  private readonly onKeyUp = (event: KeyboardEvent): void => {
    if (event.key === " " && this.mode !== "brake") this.spin.brake(false);
  };

  /** The picture is no longer where the keys go: a space that is down no longer brakes. */
  private readonly onBlur = (): void => {
    if (this.mode !== "brake") this.spin.brake(false);
  };

  // ===========================================
  // Private methods
  // ===========================================

  /**
   * Turns the rotor that is held to where the hand now is.
   *
   * @param clientX - The pointer's x in the window.
   * @param clientY - The pointer's y in the window.
   */
  private turnTo(clientX: number, clientY: number): void {
    const pick = this.picker.pick(clientX, clientY);
    if (pick.angle === undefined || pick.radius === undefined || pick.radius < DEAD_ZONE) {
      // Across the axis the angle jumps: start anew on the other side.
      this.lastAngle = undefined;
      return;
    }
    if (this.lastAngle !== undefined) {
      const turn = 2 * Math.PI;
      // The short way around.
      const delta = ((((pick.angle - this.lastAngle + Math.PI) % turn) + turn) % turn) - Math.PI;
      this.spin.drag(delta);
    }
    this.lastAngle = pick.angle;
  }

  /**
   * Keeps the pointer's events coming here, also from outside the picture.
   *
   * @param pointer - The pointer's number.
   */
  private capture(pointer: number): void {
    try {
      this.element.setPointerCapture(pointer);
    } catch {
      // A pointer that is already gone cannot be captured; the drag then
      // simply ends where the pointer leaves the picture.
    }
  }

  /** Lets go of whatever the pointer holds. */
  private end(): void {
    if (this.mode === "spin") this.spin.release();
    if (this.mode === "brake") this.spin.brake(false);
    this.mode = "idle";
    this.pointer = undefined;
    this.lastAngle = undefined;
  }

  /**
   * Says on the element what the pointer is over and doing, for the style
   * sheet to choose a cursor by.
   *
   * @param zone - What the pointer is over.
   */
  private show(zone: PickZone): void {
    this.element.dataset["zone"] = zone;
    this.element.dataset["mode"] = this.mode;
  }
}
