/** The user's records, as they are kept between runs. */
export interface SpinRecords {
  /** The fastest it ever turned on its own, in turns per minute. */
  topRpm: number;
  /** The longest it kept turning after one push, in ms. */
  longestMs: number;
  /** All turns it ever made. */
  turns: number;
}

/** No records yet. */
export const NO_RECORDS: SpinRecords = { topRpm: 0, longestMs: 0, turns: 0 };

/** What the spinner is doing right now, for a readout. */
export interface SpinTelemetry {
  /** How fast it turns, in turns per minute; never negative. */
  rpm: number;
  /** The user has hold of it. */
  held: boolean;
  /** It turns on its own. */
  spinning: boolean;
}

/** A spinner at rest. */
export const AT_REST: SpinTelemetry = { rpm: 0, held: false, spinning: false };

/**
 * Adds what happened since to the records.
 *
 * @param records - The records so far.
 * @param news - The best of, and the turns made in, the time since.
 * @returns The new records.
 */
export function mergeRecords(records: SpinRecords, news: SpinRecords): SpinRecords {
  return {
    topRpm: Math.max(records.topRpm, news.topRpm),
    longestMs: Math.max(records.longestMs, news.longestMs),
    turns: records.turns + news.turns,
  };
}

/**
 * Turns per minute of a speed.
 *
 * @param velocity - A speed in radians per second, either way around.
 * @returns The turns per minute, never negative.
 */
export function rpmOf(velocity: number): number {
  return (Math.abs(velocity) * 60) / (2 * Math.PI);
}
