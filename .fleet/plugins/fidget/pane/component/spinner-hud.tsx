import { Button, cx } from "fleet";
import { Hand, Zap } from "lucide-react";
import type { SpinRecords, SpinTelemetry } from "../../spin/model/spin-records";

/** What {@link SpinnerHud} is given. */
interface SpinnerHudProps {
  /** What the spinner is doing. */
  telemetry: SpinTelemetry;
  /** The user's records. */
  records: SpinRecords;
  /** Whether the buttons can do anything: there is a picture. */
  ready: boolean;
  /** The user wants it pushed. */
  onSpin: () => void;
  /** The user wants it stopped. */
  onStop: () => void;
}

const WHOLE = new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 });
const SHORT = new Intl.NumberFormat(undefined, { notation: "compact", maximumFractionDigits: 1 });

/**
 * A time as minutes and seconds.
 *
 * @param ms - The time in ms.
 * @returns It as `m:ss`.
 */
function clock(ms: number): string {
  const seconds = Math.round(ms / 1000);
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

/**
 * The strip below the picture: how fast it turns, the records, and the two
 * buttons for those who would rather not flick.
 *
 * @param props - The readout's numbers and what the buttons do.
 * @returns The strip.
 */
export function SpinnerHud({ telemetry, records, ready, onSpin, onStop }: SpinnerHudProps) {
  // A record shows as it is being set, not a few seconds later.
  const top = Math.max(records.topRpm, telemetry.spinning ? telemetry.rpm : 0);
  const moving = telemetry.rpm >= 0.5;
  return (
    <div className="fidget-hud">
      <div className="fidget-readout">
        <div className={cx("fidget-speed", !moving && "is-still")}>
          <span className="fidget-rpm">{WHOLE.format(telemetry.rpm)}</span>
          <span className="fidget-unit">rpm</span>
        </div>
        <div className="fidget-records">
          <span data-tip="The fastest it ever turned on its own">Top {WHOLE.format(top)}</span>
          <span data-tip="The longest it kept turning after one push">Longest {clock(records.longestMs)}</span>
          <span data-tip="All the turns it ever made">{SHORT.format(Math.floor(records.turns))} turns</span>
        </div>
      </div>
      <div className="fidget-actions">
        <Button variant="primary" size="sm" icon={<Zap size={13} />} disabled={!ready} onClick={onSpin}>Spin</Button>
        <Button size="sm" icon={<Hand size={13} />} disabled={!ready || !moving} onClick={onStop}>Stop</Button>
      </div>
    </div>
  );
}
