/** What a hand can do to the spinner. */
export interface SpinControls {
  /** Takes hold of the rotor. */
  grab(): void;
  /**
   * Turns the rotor that is held.
   *
   * @param delta - By how much, in radians; positive is counter-clockwise seen from above.
   */
  drag(delta: number): void;
  /** Lets go of the rotor, which keeps the speed of the hand. */
  release(): void;
  /**
   * Presses on the rotor to slow it down, or stops doing so.
   *
   * @param on - Whether to brake.
   */
  brake(on: boolean): void;
  /**
   * Gives the rotor a push.
   *
   * @param delta - How much speed to add, in rad/s.
   */
  nudge(delta: number): void;
}

/** What a button can do to the spinner. */
export interface SpinActions {
  /** Gives the rotor a good push, the way it turns or last turned. */
  flick(): void;
  /** Slows the rotor down until it is at rest. */
  halt(): void;
}

/** How the user looks at the spinner. */
export interface ViewControls {
  /**
   * Moves the eye around the spinner.
   *
   * @param dx - How far the pointer went to the right, in CSS pixels.
   * @param dy - How far it went down.
   */
  orbit(dx: number, dy: number): void;
  /** Goes back to the usual point of view. */
  resetView(): void;
}

/** The part of the picture a pointer is over. */
export type PickZone = "hub" | "rotor" | "outside";

/** What a pointer is over. */
export interface Pick {
  zone: PickZone;
  /**
   * Where the pointer is on the spinner's upper face, as the angle around its
   * axis in radians; undefined when it points past the table's horizon.
   */
  angle?: number;
  /** How far from the axis that is, in mm. */
  radius?: number;
}

/** Tells what of the spinner a point of the window is over. */
export interface SpinnerPicker {
  /**
   * @param clientX - The point's x in the window, in CSS pixels.
   * @param clientY - The point's y in the window.
   * @returns What is there.
   */
  pick(clientX: number, clientY: number): Pick;
}
