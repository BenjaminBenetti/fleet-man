import { confirm, usePane, useStored, useTheme, type PaneProps } from "fleet";
import { useEffect, useMemo, useState } from "react";
import { mergeRecords, NO_RECORDS, type SpinRecords } from "../../spin/model/spin-records";
import { DEFAULT_ARMS, designFor } from "../../spinner/model/spinner-design";
import { bodyColorOf, DEFAULT_BODY_COLOR } from "../../theme/model/body-color";
import { AppearanceResolver } from "../../theme/service/appearance-resolver";
import { CanvasColorParser } from "../../theme/service/color-parser";
import { useSpinnerEngine } from "../hook/use-spinner-engine";
import "../style/fidget.css";
import { SpinnerHud } from "./spinner-hud";
import { SpinnerStage } from "./spinner-stage";
import { SpinnerToolbar } from "./spinner-toolbar";

/**
 * The pane: a fidget spinner to play with, between a strip of choices and a
 * strip of numbers.
 *
 * ```
 *   ┌──────────────────────────────────────────┐
 *   │ ● ● ● ● ● ● ● ● ●        [2|3|4|5]   ⋯   │  SpinnerToolbar
 *   ├──────────────────────────────────────────┤
 *   │                                          │
 *   │               the spinner                │  SpinnerStage
 *   │                                          │
 *   ├──────────────────────────────────────────┤
 *   │ 1,284 rpm                  [Spin] [Stop] │  SpinnerHud
 *   │ Top 2,104 · Longest 1:12 · 12K turns     │
 *   └──────────────────────────────────────────┘
 * ```
 *
 * What the user chose and the records are kept between runs.
 *
 * @param _ - The pane's props; it is of the app, so there are none to use.
 * @returns The pane.
 */
export function FidgetPane(_: PaneProps) {
  const pane = usePane();
  const theme = useTheme();
  const [color, setColor] = useStored<string>("color", DEFAULT_BODY_COLOR);
  const [arms, setArms] = useStored<number>("arms", DEFAULT_ARMS);
  const [records, setRecords] = useStored<SpinRecords>("records", NO_RECORDS);
  const [played, setPlayed] = useStored<boolean>("played", false);
  const [canvas, setCanvas] = useState<HTMLCanvasElement | null>(null);

  const design = useMemo(() => designFor(arms), [arms]);
  const resolver = useMemo(() => new AppearanceResolver(new CanvasColorParser(pane.window.document)), [pane.window]);
  const appearance = useMemo(() => resolver.resolve(theme, bodyColorOf(color)), [resolver, theme, color]);
  const onRecords = (news: SpinRecords) => setRecords((was) => mergeRecords(was, news));

  const { controls, telemetry, failure } = useSpinnerEngine(canvas, { window: pane.window, visible: pane.visible, design, appearance, onRecords });

  // Once it has spun, the user knows how: the hint is not shown again.
  useEffect(() => {
    if (telemetry.spinning && !played) setPlayed(true);
  }, [telemetry.spinning, played]);

  const forgetRecords = async () => {
    const sure = await confirm({ title: "Forget the records?", body: "The top speed, the longest spin and the count of turns start again from nothing.", confirm: "Forget", danger: true });
    if (sure) setRecords(NO_RECORDS);
  };

  return (
    <div className="fidget">
      <SpinnerToolbar
        color={color}
        arms={design.arms}
        onColor={setColor}
        onArms={setArms}
        onResetView={() => controls?.resetView()}
        onResetRecords={() => void forgetRecords()}
      />
      <SpinnerStage onCanvas={setCanvas} failure={failure} hint={!played && !telemetry.held} />
      <SpinnerHud telemetry={telemetry} records={records} ready={!!controls} onSpin={() => controls?.flick()} onStop={() => controls?.halt()} />
    </div>
  );
}
