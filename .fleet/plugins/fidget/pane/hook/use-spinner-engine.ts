import { useEffect, useRef, useState } from "react";
import { SpinnerEngine } from "../../engine/service/spinner-engine";
import { WindowFrameScheduler } from "../../engine/service/window-frame-scheduler";
import type { SpinActions, ViewControls } from "../../interaction/model/controls";
import { PointerController } from "../../interaction/service/pointer-controller";
import type { Appearance } from "../../render/model/render-frame";
import type { SpinnerRenderer } from "../../render/service/spinner-renderer";
import { WebGlSpinnerRenderer } from "../../render/service/webgl-spinner-renderer";
import { AT_REST, type SpinRecords, type SpinTelemetry } from "../../spin/model/spin-records";
import { SpinSimulation } from "../../spin/service/spin-simulation";
import type { SpinnerDesign } from "../../spinner/model/spinner-design";
import { CameraPicker } from "../../view/service/camera-picker";
import { OrbitCamera } from "../../view/service/orbit-camera";

/** What the engine is told from outside. */
export interface SpinnerEngineOptions {
  /** The window the picture is in; another one once the pane was moved out. */
  window: Window;
  /** Whether the pane can be seen. */
  visible: boolean;
  design: SpinnerDesign;
  appearance: Appearance;
  /**
   * Something happened that is worth keeping.
   *
   * @param news - The best of, and the turns made in, the time since the last call.
   */
  onRecords: (news: SpinRecords) => void;
}

/** What the pane gets of the engine. */
export interface SpinnerEngineHandle {
  /** What buttons can do; undefined while there is no picture. */
  controls: (SpinActions & ViewControls) | undefined;
  /** What the spinner is doing. */
  telemetry: SpinTelemetry;
  /** Why there is no picture, when there is none. */
  failure: string | undefined;
}

/** The sharpest the picture is drawn: device pixels for a CSS pixel. */
const SHARPEST = 2;

/** The most device pixels the picture is made of; a larger one is drawn coarser. */
const MOST_PIXELS = 2_600_000;

/**
 * Runs a spinner on a canvas for as long as the component is there.
 *
 * The spinner itself (how it turns, where the eye is) outlives the picture:
 * a window that lost its graphics, or a pane moved to another window, gets a
 * new renderer and goes on where it was.
 *
 * ```
 *   kept for the pane's life        made anew per canvas and window
 *   ────────────────────────        ──────────────────────────────────────
 *   SpinSimulation, OrbitCamera ──► SpinnerEngine ◄── WebGlSpinnerRenderer
 *                                        ▲  ▲
 *                     PointerController ─┘  └─ ResizeObserver
 * ```
 *
 * @param canvas - The element to draw on, once there is one.
 * @param options - What the engine is told from outside.
 * @returns The buttons' controls, the readout and what went wrong.
 */
export function useSpinnerEngine(canvas: HTMLCanvasElement | null, options: SpinnerEngineOptions): SpinnerEngineHandle {
  const [world] = useState(() => ({ simulation: new SpinSimulation({ now: () => performance.now() }), camera: new OrbitCamera() }));
  const [engine, setEngine] = useState<SpinnerEngine>();
  const [telemetry, setTelemetry] = useState<SpinTelemetry>(AT_REST);
  const [failure, setFailure] = useState<string>();
  /** Counts the times the graphics card gave the picture back after taking it away. */
  const [restored, setRestored] = useState(0);
  const latest = useRef(options);
  latest.current = options;
  const { window: win, visible, design, appearance } = options;

  useEffect(() => {
    if (!canvas) return;
    let renderer: SpinnerRenderer;
    try {
      renderer = new WebGlSpinnerRenderer(canvas);
    } catch (e) {
      setFailure(e instanceof Error ? e.message : String(e));
      return;
    }
    setFailure(undefined);
    const made = new SpinnerEngine(
      { renderer, simulation: world.simulation, camera: world.camera, scheduler: new WindowFrameScheduler(win) },
      { telemetry: setTelemetry, records: (news) => latest.current.onRecords(news) },
    );
    made.setDesign(latest.current.design);
    made.setAppearance(latest.current.appearance);
    made.setVisible(latest.current.visible);

    const picker = new CameraPicker(world.camera, () => canvas.getBoundingClientRect(), () => made.pickTarget());
    const pointer = new PointerController(canvas, made, made, picker);

    const fit = () => {
      const { width, height } = canvas.getBoundingClientRect();
      if (width < 1 || height < 1) return;
      const scale = Math.min(win.devicePixelRatio || 1, SHARPEST, Math.sqrt(MOST_PIXELS / (width * height)));
      canvas.width = Math.max(1, Math.round(width * scale));
      canvas.height = Math.max(1, Math.round(height * scale));
      made.resize(canvas.width, canvas.height);
    };
    const observer = new (win as Window & typeof globalThis).ResizeObserver(fit);
    observer.observe(canvas);
    fit();

    const stop = new AbortController();
    canvas.addEventListener("webglcontextlost", (event) => event.preventDefault(), { signal: stop.signal });
    canvas.addEventListener("webglcontextrestored", () => setRestored((n) => n + 1), { signal: stop.signal });

    setEngine(made);
    return () => {
      stop.abort();
      observer.disconnect();
      pointer.dispose();
      made.dispose();
      setEngine(undefined);
      // A canvas that is gone for good should not keep its graphics until
      // the garbage collector comes around: windows only get so many.
      win.setTimeout(() => {
        if (!canvas.isConnected) canvas.getContext("webgl2")?.getExtension("WEBGL_lose_context")?.loseContext();
      }, 0);
    };
  }, [canvas, win, world, restored]);

  useEffect(() => engine?.setDesign(design), [engine, design]);
  useEffect(() => engine?.setAppearance(appearance), [engine, appearance]);
  useEffect(() => engine?.setVisible(visible), [engine, visible]);

  return { controls: engine, telemetry, failure };
}
