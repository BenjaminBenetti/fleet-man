/** Tells the time. */
export interface Clock {
  /**
   * @returns The time in ms, counted from some moment that stays the same.
   */
  now(): number;
}
