// The map itself: React Flow pans and zooms, everything in it is projected here.
import { ReactFlow, ReactFlowProvider, useReactFlow, ViewportPortal } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { useCallback, useEffect, useId, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type PointerEvent, type Ref } from "react";
import { cx } from "../shared/kit";
import { usePanelDocument } from "../visibility";
import { isFailing, rate } from "../shared/words";
import { Blocks } from "./Blocks";
import { bodyBox, extent, fitWorld, flagCorner, hasFlag, labelBox, reach, roomFor, titleBox, TOOLS } from "./boxes";
import { farness, FLAT, HOME, isFlat, limited, revealed, type, viewOf, ZOOM, zoomOf, zoomStep, type Camera } from "./camera";
import { chipGrid, placeChips, type Wish } from "./chips";
import { FEW } from "./density";
import { Flow } from "./flow";
import { type Angle, type Box, type View } from "./geometry";
import { fails, Lines, Plates, Shadows, type Lit } from "./Ground";
import type { Look } from "./look";
import type { Item, Line, Scene } from "./prepare";
import { sharedCells, STEP, type Route } from "./routing";
import { Chips, failureChip, Labels, lineNote, Titles } from "./Tags";
import type { World } from "./world";

export interface CanvasHandle { fit: () => void; flat: (on: boolean) => void; show: (items: readonly string[]) => void; /** Moves the keyboard to a block. */ focus: (item?: string) => void }
export interface CanvasProps {
  /** A large map sizes its viewport before inserting the blocks. */
  draw: boolean;
  scene: Scene; world: World; lines: readonly Line[]; routes: ReadonlyMap<string, Route>;
  selected?: { item?: string; line?: string };
  /** What the selection, a trace or a search lights up. */
  lit?: Lit;
  look?: Look;
  /** Only the lines of what is pointed at or selected are drawn. */
  quiet: boolean;
  still: boolean;
  /** Nobody can say whether it is still so. */
  stale: boolean;
  camera?: Camera; onCamera?: (c: Camera) => void; onAngle: (a: Angle) => void;
  describe: (i: Item) => string;
  onItem: (i: Item) => void; /** All the lines that run where it was clicked. */ onLine: (l: readonly Line[]) => void; onNothing: () => void; onCollapse: (group: string) => void;
  /** The item or line pointed at, so that its owner can work out lines on demand. */
  onPoint: (at: { item?: string; line?: string }) => void; pointed: { item?: string; line?: string };
}

export function Canvas(p: CanvasProps & { ref?: Ref<CanvasHandle> }) {
  return <ReactFlowProvider><Inner {...p} /></ReactFlowProvider>;
}

/** The moving dots. While the map turns they are away. */
function Dots({ lines, routes, view, lit, away, hold }: Pick<CanvasProps, "lines" | "routes" | "lit"> & { view: View; away: boolean; hold: boolean }) {
  const at = useRef<HTMLDivElement>(null), flow = useRef<Flow>(undefined);
  // Adopting the same elements in a pop-out cancels their Web Animations.
  const doc = usePanelDocument();
  useEffect(() => {
    const f = (flow.current = new Flow(at.current!));
    return () => f.clear();
  }, [doc]);
  useEffect(() => {
    if (away) flow.current?.hide();
    else flow.current?.sync(lines, routes, view, (l) => !lit || lit.lines.has(l.id), (l) => fails(l, lit));
  }, [doc, lines, routes, view, lit, away]);
  useEffect(() => flow.current?.pause(hold), [doc, hold]);
  return <div className="av-dots" ref={at} />;
}

const NONE = {}, NOTHING: ReadonlyMap<string, number> = new Map();
/** Room for what is said beside the block of a map with only one, in pixels. */
const FACTS = 120;
/** Nothing moves after this long without a sign of the reader. */
const REST = 45_000;
const REDUCED = "(prefers-reduced-motion: reduce)";
/** Beyond this, a separate opacity animation for every path on hover can
 * stall a turn. Their colours change immediately instead. */
const FADE_LIMIT = 60;

type Viewport = { x: number; y: number; zoom: number };

function Inner({ draw, scene, world, lines, routes, selected, lit, look, quiet, still, stale, camera, onCamera, onAngle, describe, onItem, onLine, onNothing, onCollapse, onPoint, pointed, ref }: CanvasProps & { ref?: Ref<CanvasHandle> }) {
  const flow = useReactFlow(), prefix = `av${useId().replace(/\W/g, "")}`;
  const stage = useRef<HTMLDivElement>(null);
  const doc = usePanelDocument();
  const [angle, setAngle] = useState<Angle>(camera ?? HOME), [turnFrom, setTurnFrom] = useState<View>(), [step, setStep] = useState(zoomStep(camera?.zoom ?? 1)), [current, setCurrent] = useState<string>();
  const turning = !!turnFrom, view = useMemo(() => viewOf(angle), [angle]), few = world.nodes.length <= FEW && !world.beside;
  const now = useRef({ view, world, routes, look, few, onItem, auto: camera?.auto ?? true, size: { w: 0, h: 0 }, /** Where the reader was before the details opened. */ before: undefined as (Viewport & { auto: boolean }) | undefined });
  Object.assign(now.current, { view, world, routes, look, few, onItem });

  /** `before` is what to come back to: the details are not a place on the map. */
  const tell = useCallback(() => {
    // A transition can finish after the tab was hidden, or its instance changed.
    if (!stage.current || !flow.viewportInitialized) return;
    const { view: v, auto, before } = now.current;
    onCamera?.({ ...flow.getViewport(), auto, ...before, yaw: v.yaw, pitch: v.pitch });
  }, [flow, onCamera]);
  const motion = (duration: number) => stage.current?.ownerDocument.defaultView?.matchMedia(REDUCED).matches ? 0 : duration;
  const fitting = useCallback((at = now.current.view): Viewport | undefined => {
    const { world: w, routes: r, size, few: some } = now.current;
    return fitWorld(w, at, size.w - (some ? FACTS : 0), size.h, r.values(), some ? ZOOM.few : undefined, TOOLS);
  }, []);
  const fit = useCallback((duration = 0) => {
    const v = fitting();
    if (v) void flow.setViewport(v, { duration: motion(duration) }).then(tell);
  }, [flow, tell, fitting]);
  /** Moves the map no farther than it takes to have these in view. */
  const reveal = useCallback((must: readonly string[], near: ReadonlyMap<string, number>, duration: number, from: Viewport = flow.getViewport()) => {
    const { world: w, view: at, size } = now.current;
    if (!size.w || !size.h) return;
    const box = (id: string): Box[] => { const n = w.at.get(id); return n ? [reach(n, w, at, from.zoom)] : []; };
    const groups = new Set([...must, ...near.keys()].map((id) => w.at.get(id)?.item.group)), titles = w.plates.flatMap((p) => (groups.has(p.id) ? (titleBox(p, w.nodes, at, from.zoom) ?? []) : []));
    const to = revealed({ must: must.flatMap(box), near: [...[...near].flatMap(([id, weight]) => box(id).map((b) => ({ box: b, weight }))), ...titles.map((b) => ({ box: b, weight: 0.3 }))] }, from, size.w, size.h, undefined, TOOLS);
    void flow.setViewport(to, { duration: motion(duration) }).then(tell);
  }, [flow, tell]);

  // Fit when there is first something to fit to, and again on every new size
  // until the reader moves the map: a restored panel starts with no size. With
  // details open what they are about stays in view instead.
  useLayoutEffect(() => {
    if (!flow.viewportInitialized) return;
    const el = stage.current!, Observer = el.ownerDocument.defaultView?.ResizeObserver ?? ResizeObserver;
    const watch = new Observer(([e]) => {
      const w = e!.contentRect.width, h = e!.contentRect.height, { size, look: l, before } = now.current;
      if (w === size.w && h === size.h) return;
      const first = !size.w || !size.h;
      now.current.size = { w, h };
      if (!w || !h) return;
      if (l && before) reveal(l.must, l.near, 0, first ? start(before) : undefined);
      else if (now.current.auto) fit();
    });
    watch.observe(el);
    return () => watch.disconnect();
  }, [doc, flow, fit, reveal]);
  /** For a map that opens with something selected: about as large as it will be. */
  const start = (at: Viewport & { auto: boolean }): Viewport => {
    if (!at.auto) return at;
    const fitted = fitting() ?? at;
    return { ...fitted, zoom: Math.max(ZOOM.read + 0.1, fitted.zoom) };
  };
  // The details open, turn to something else, or close. This runs once the page
  // has its new layout: the map moves in the size it has with them.
  useLayoutEffect(() => {
    if (!flow.viewportInitialized) return;
    const n = now.current, el = stage.current!, w = el.clientWidth, h = el.clientHeight, first = !n.size.w || !n.size.h;
    if (w && h) n.size = { w, h };
    if (look) {
      n.before ??= { ...flow.getViewport(), auto: n.auto };
      n.auto = false;
      if (w && h) reveal(look.must, look.near, first ? 0 : 260, first ? start(n.before) : undefined);
    } else if (n.before) {
      const { auto, ...back } = n.before;
      n.before = undefined;
      n.auto = auto;
      if (auto) fit(260);
      else void flow.setViewport(back, { duration: motion(260) }).then(tell);
    } else if (first && w && h && n.auto) fit();
  }, [look?.key, flow.viewportInitialized]);
  /** The reader took the map somewhere: it stays there. */
  const taken = () => { now.current.auto = false; if (now.current.before) Object.assign(now.current.before, { ...flow.getViewport(), auto: false }); };
  const size = useMemo(() => { const e = extent(world, viewOf(HOME)); return `${Math.round(e.x)} ${Math.round(e.y)} ${Math.round(e.width)} ${Math.round(e.height)}`; }, [world]);
  const lastSize = useRef(size);
  useEffect(() => {
    if (lastSize.current !== size && now.current.auto && flow.viewportInitialized) fit(280);
    lastSize.current = size;
  }, [size, fit, flow.viewportInitialized]);

  // ---- turning -------------------------------------------------------------------
  /** Turns around what is in the middle of the panel. */
  const turn = useCallback((next: Angle) => {
    const { view: old, size } = now.current, v = flow.getViewport(), g = old.ground((size.w / 2 - v.x) / v.zoom, (size.h / 2 - v.y) / v.zoom), to = viewOf(next), p = to.at(g.x, g.y);
    now.current.view = to;
    setAngle(next);
    void flow.setViewport({ zoom: v.zoom, x: size.w / 2 - p.x * v.zoom, y: size.h / 2 - p.y * v.zoom });
  }, [flow]);
  const settled = useCallback(() => {
    setTurnFrom(undefined);
    onAngle({ yaw: now.current.view.yaw, pitch: now.current.view.pitch });
    if (now.current.auto) fit(200);
    else tell();
  }, [fit, tell, onAngle]);
  // A pop-out has its own frame IDs. Cancel each request on the window that
  // made it, including when the map disappears halfway through a turn.
  const animation = useRef<{ win: Window; id: number; to?: Angle }>(undefined);
  const cancelTurn = useCallback(() => {
    const a = animation.current;
    if (a) a.win.cancelAnimationFrame(a.id);
    animation.current = undefined;
  }, []);
  useLayoutEffect(() => cancelTurn, [cancelTurn]);
  const turnTo = useCallback((to: Angle) => {
    const from = { yaw: now.current.view.yaw, pitch: now.current.view.pitch }, win = stage.current!.ownerDocument.defaultView!, begun = win.performance.now();
    cancelTurn();
    if (win.matchMedia(REDUCED).matches) { turn(to); settled(); return; }
    setTurnFrom(now.current.view);
    const tick = (t: number) => {
      const k = Math.min(1, Math.max(0, (t - begun) / 420)), e = 1 - (1 - k) ** 3;
      turn({ yaw: from.yaw + (to.yaw - from.yaw) * e, pitch: from.pitch + (to.pitch - from.pitch) * e });
      if (k < 1) animation.current = { win, id: win.requestAnimationFrame(tick), to };
      else { animation.current = undefined; settled(); }
    };
    animation.current = { win, id: win.requestAnimationFrame(tick), to };
  }, [turn, settled, cancelTurn]);
  const drag = useRef<{ x: number; y: number; from: Angle; moved: boolean; next?: Angle }>(undefined);
  const orbits = (e: { button: number; shiftKey: boolean }) => e.button === 2 || (e.button === 0 && e.shiftKey);
  const down = (e: PointerEvent<HTMLDivElement>) => {
    // Keys work after a click anywhere on the map.
    if (!e.currentTarget.contains(e.currentTarget.ownerDocument.activeElement)) e.currentTarget.focus({ preventScroll: true });
    if (!orbits(e)) return;
    e.stopPropagation();
    e.currentTarget.setPointerCapture(e.pointerId);
    drag.current = { x: e.clientX, y: e.clientY, from: angle, moved: false };
  };
  const dragged = (e: PointerEvent<HTMLDivElement>) => {
    const d = drag.current;
    if (!d) return;
    const dx = e.clientX - d.x, dy = e.clientY - d.y;
    if (!d.moved && Math.hypot(dx, dy) < 4) return;
    if (!d.moved) { cancelTurn(); setTurnFrom(now.current.view); }
    d.moved = true;
    d.next = limited({ yaw: d.from.yaw - dx * 0.3, pitch: d.from.pitch + dy * 0.3 });
    const win = e.currentTarget.ownerDocument.defaultView!;
    animation.current ??= { win, id: win.requestAnimationFrame(() => { animation.current = undefined; if (d.next) turn(d.next); }) };
  };
  const up = () => {
    const d = drag.current;
    drag.current = undefined;
    if (!d?.moved) return;
    cancelTurn();
    if (d.next) turn(d.next);
    settled();
  };

  // ---- what moves by itself --------------------------------------------------------
  const [resting, setResting] = useState(false);
  // A hidden CSS layer would still run Web Animations. Consult the pop-out's
  // own media query before creating any dots, and react to preference changes.
  const [reduced, setReduced] = useState(true);
  useLayoutEffect(() => {
    const pref = stage.current!.ownerDocument.defaultView!.matchMedia(REDUCED);
    const read = () => setReduced(pref.matches);
    read();
    pref.addEventListener("change", read);
    return () => pref.removeEventListener("change", read);
  }, [doc]);
  // A frame requested in a closing pop-out will never run. Finish the
  // requested turn here so the projection and the toolbar agree.
  useLayoutEffect(() => {
    const a = animation.current;
    if (!a || (a.win === stage.current?.ownerDocument.defaultView && !reduced && !still)) return;
    if (!a.to) return up();
    cancelTurn();
    turn(a.to);
    settled();
  }, [doc, reduced, still]);
  const moving = routes.size > 0 && !reduced && lines.some((l) => l.source === "traces" && (l.rps ?? 0) > 0);
  useEffect(() => {
    if (!moving || still) return;
    const el = stage.current!, win = el.ownerDocument.defaultView!;
    let t = 0;
    const wake = () => { setResting(false); win.clearTimeout(t); t = win.setTimeout(() => setResting(true), REST); };
    wake();
    const signs = ["pointermove", "pointerdown", "wheel", "keydown"] as const;
    for (const s of signs) el.addEventListener(s, wake, { passive: true });
    return () => { win.clearTimeout(t); for (const s of signs) el.removeEventListener(s, wake); };
  }, [doc, selected?.item, selected?.line, moving, still]);
  const hold = still || resting || reduced;

  // ---- keys --------------------------------------------------------------------------
  const show = useCallback((ids: readonly string[]) => {
    const n = now.current, { w, h } = n.size, v = flow.getViewport(), boxes = ids.flatMap((id) => { const at = n.world.at.get(id); return at ? [reach(at, n.world, n.view, v.zoom)] : []; });
    if (!boxes.length || !w || (v.zoom >= 0.5 && boxes.every((b) => b.x * v.zoom + v.x > 8 && b.y * v.zoom + v.y > 8 && (b.x + b.width) * v.zoom + v.x < w - 8 && (b.y + b.height) * v.zoom + v.y < h - 8))) return;
    taken();
    reveal(ids, NOTHING, 260);
  }, [flow, reveal]);
  const focusOn = (id: string | undefined) => {
    if (id) setCurrent(id);
    (id ? stage.current?.querySelector<HTMLElement>(`[data-label="${CSS.escape(id)}"] .av-name`) : stage.current)?.focus({ preventScroll: true });
  };
  const reset = useCallback(() => {
    if (now.current.before) now.current.before.auto = true;
    else now.current.auto = true;
    fit(260);
  }, [fit]);
  useImperativeHandle(ref, () => ({
    fit: reset,
    flat: (on) => turnTo(on ? FLAT : HOME),
    show, focus: (id) => focusOn(id && world.at.has(id) ? id : undefined),
  }), [reset, turnTo, show, world]);

  const first = useMemo(() => [...world.nodes].sort((a, b) => view.at(a.x, a.y).x - view.at(b.x, b.y).x)[0]?.item.id, [world, view]);
  const stop = current && world.at.has(current) ? current : selected?.item ?? first;
  const focus = (id: string | undefined) => {
    if (!id) return;
    focusOn(id);
    show([id]);
  };
  // One that had the keyboard and is gone hands it to the nearest one there is.
  const within = useRef(false), last = useRef<{ x: number; y: number }>(undefined);
  useLayoutEffect(() => {
    const doc = stage.current!.ownerDocument, on = doc.activeElement?.closest<HTMLElement>("[data-label]")?.dataset["label"], at = on === undefined ? undefined : world.at.get(on);
    if (at) last.current = { x: at.x, y: at.y };
    else if (within.current && doc.activeElement === doc.body) { const l = last.current; focusOn(l && [...world.nodes].sort((a, b) => Math.hypot(a.x - l.x, a.y - l.y) - Math.hypot(b.x - l.x, b.y - l.y))[0]?.item.id); }
  });
  const keys = (e: KeyboardEvent) => {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const arrow = ({ ArrowRight: [1, 0], ArrowLeft: [-1, 0], ArrowDown: [0, 1], ArrowUp: [0, -1] } as Record<string, [number, number]>)[e.key];
    const done = () => { e.preventDefault(); e.stopPropagation(); };
    if (arrow && e.shiftKey) {
      done();
      cancelTurn();
      turn(limited({ yaw: angle.yaw - arrow[0] * 5, pitch: angle.pitch + arrow[1] * 5 }));
      settled();
      return;
    }
    if (arrow) {
      done();
      const here = stop ? world.at.get(stop) : undefined;
      if (!here) return focus(first);
      const p = view.at(here.x, here.y);
      let best: string | undefined, least = Infinity;
      for (const n of world.nodes) {
        const q = view.at(n.x, n.y), dx = q.x - p.x, dy = q.y - p.y, ahead = dx * arrow[0] + dy * arrow[1], aside = Math.abs(dx * arrow[1] + dy * arrow[0]);
        if (ahead < 12 || aside > ahead * 2.2) continue;
        if (ahead + aside * 1.8 < least) [best, least] = [n.item.id, ahead + aside * 1.8];
      }
      return focus(best);
    }
    if (e.key === "Home") { done(); focus(first); }
    else if (e.key === "+" || e.key === "=") { done(); void flow.zoomIn({ duration: motion(160) }).then(() => { taken(); tell(); }); }
    else if (e.key === "-") { done(); void flow.zoomOut({ duration: motion(160) }).then(() => { taken(); tell(); }); }
    else if (e.key === "0") { done(); reset(); }
    else if (e.key.toLowerCase() === "c" && stop) {
      const group = world.at.get(stop)?.item.group;
      if (group && world.plates.some((p) => p.id === group)) { done(); onCollapse(group); }
    } else if (e.key.toLowerCase() === "l" && stop) {
      // Through the lines of the block one is at.
      // A quiet map may not be drawing these lines until one is chosen.
      const own = scene.lines.filter((l) => l.from === stop || l.to === stop);
      const i = own.findIndex((l) => l.id === selected?.line);
      if (own.length) { done(); onLine([own[(i + (e.shiftKey ? own.length - 1 : 1) + (i < 0 && e.shiftKey ? 1 : 0)) % own.length]!]); }
    }
  };

  // ---- the picture -----------------------------------------------------------------------
  const zoom = zoomOf(step), far = farness(zoom), sizes = type(zoom), pointsTo = useMemo((): Lit | undefined => {
    const own = pointed.item ? new Set(lines.filter((l) => l.from === pointed.item || l.to === pointed.item).map((l) => l.id)) : pointed.line ? new Set([pointed.line]) : undefined;
    return own?.size ? { items: new Set(lines.filter((l) => own.has(l.id)).flatMap((l) => [l.from, l.to])), lines: own, soft: true } : undefined;
  }, [pointed, lines]);
  // Pointing at a line of the selection narrows it down; elsewhere it shows what a click would.
  const light = lit && !lit.soft ? lit : pointsTo;
  // What is written on the lines, where there is room for it.
  const wishes = useMemo(() => {
    if (turning || !routes.size) return [];
    const wishes: Wish[] = [], way = lit?.way, own = selected?.item && lit && !way && lit.lines.size <= 9;
    for (const l of lines) {
      const failure = isFailing(l) ? failureChip(l.id, l.errors!) : undefined, time = way?.notes.get(l.id);
      if (l.id === pointed.line || l.id === selected?.line) wishes.push({ id: l.id, text: lineNote(l), weight: 100, must: true });
      else if (time !== undefined) wishes.push({ id: l.id, text: time, weight: way!.line === l.id ? 60 : 50, must: way!.line === l.id });
      else if (own && lit.lines.has(l.id) && l.source === "traces" && l.rps !== undefined) wishes.push({ id: l.id, text: [rate(l.rps), failure?.text].filter(Boolean).join(" · "), weight: failure ? 30 : 20 });
      else if (failure && !way && (!light || light.lines.has(l.id))) wishes.push(failure);
    }
    return wishes;
  }, [turning, !!routes.size, lines, lit, light, pointed.line, selected]);
  const shared = useMemo(() => sharedCells(routes.values()), [routes]);
  const grid = useMemo(() => wishes.length ? chipGrid(routes, view, shared) : undefined, [!!wishes.length, routes, view, shared]);
  const chips = useMemo(() => {
    if (!grid) return [];
    const taken = world.nodes.flatMap((n) => {
      const label = labelBox(n, world, view, zoom);
      label.height += 2; // top and bottom border
      const boxes = [label, { ...bodyBox(n, view), block: true }];
      if (hasFlag(n.item, lit?.way?.item === n.item.id)) {
        const p = view.at(n.x, n.y), corner = flagCorner(n.item, view), size = sizes.mark * 1.5;
        boxes.push({ x: p.x + corner.x - size / 2, y: p.y + corner.y - size / 2, width: size, height: size });
      }
      return boxes;
    });
    for (const p of world.plates) { const t = titleBox(p, world.nodes, view, zoom); if (t) taken.push(t); }
    return placeChips(wishes, routes, view, zoom, taken, grid);
  }, [wishes, grid, routes, world, view, zoom, sizes.mark, lit?.way?.item]);
  const wrong = useCallback((id: string) => (lit?.way ? lit.way.line === id : lines.some((l) => l.id === id && isFailing(l))), [lit, lines]);
  const point = useCallback((item: string | undefined) => onPoint(item ? { item } : NONE), [onPoint]);
  // Where lines have joined up, a click means all of them.
  const pickLine = useCallback((l: Line, e: MouseEvent) => {
    if (e.detail > 1) return;
    const r = stage.current!.getBoundingClientRect(), v = flow.getViewport(), at = now.current.view.ground((e.clientX - r.left - v.x) / v.zoom, (e.clientY - r.top - v.y) / v.zoom);
    const here = (id: string) => routes.get(id)?.cells.some((c) => Math.hypot(c.x - at.x, c.y - at.y) < STEP * 0.75);
    onLine(here(l.id) ? [l, ...lines.filter((o) => o.id !== l.id && o.to === l.to && here(o.id))] : [l]);
  }, [flow, routes, lines, onLine]);
  const pointLine = useCallback((line: string | undefined) => onPoint(line ? { line } : NONE), [onPoint]);
  // The second click of a double click is meant for what the first one was.
  const pick = useCallback((i: Item, e: MouseEvent) => {
    const item = now.current.world.at.get(i.id)?.item;
    if (item && e.detail < 2) { setCurrent(i.id); now.current.onItem(item); }
  }, []);

  // A newer reading of CPU, memory or traffic leaves the solids and their
  // shadows alone. The labels and the click handler use the latest readings.
  const forms = useMemo(() => JSON.stringify(world.nodes.map(({ item: i, x, y }) =>
    [i.id, x, y, i.name, i.form, i.state, i.trouble, i.slices, i.cubes, i.node?.product, i.node?.runtime])), [world]);
  const drawing = useMemo(() => world, [forms]);

  return (
    <div ref={stage} tabIndex={-1} className={cx("av-stage", turning && "is-turning", hold && "is-still", stale && "is-stale", isFlat(angle) && "is-flat")} data-far={far} role="group"
      aria-label="Map of the application. Arrow keys go from block to block, Enter opens one, L goes through its lines, C collapses its group."
      style={{ "--av-name-size": `${sizes.name.toFixed(2)}px`, "--av-note-size": `${sizes.note.toFixed(2)}px`, "--av-title-size": `${sizes.title.toFixed(2)}px`, "--av-mark-size": `${sizes.mark.toFixed(2)}px`, "--av-label": `${roomFor(world, view, zoom).toFixed(0)}px`, "--av-px": (1 / zoom).toFixed(3), "--av-thick": Math.max(1, 0.8 / zoom).toFixed(2) } as React.CSSProperties}
      onPointerDownCapture={down} onPointerMove={dragged} onPointerUp={up} onPointerCancel={up} onMouseDownCapture={(e) => orbits(e) && e.stopPropagation()} onContextMenu={(e) => e.preventDefault()} onKeyDown={keys}
      onFocus={(e) => { within.current = true; const id = (e.target as HTMLElement).closest<HTMLElement>("[data-label]")?.dataset["label"], at = id === undefined ? undefined : world.at.get(id); if (at) last.current = { x: at.x, y: at.y }; }} onBlur={(e) => { within.current = e.currentTarget.contains(e.relatedTarget); }}>
      <ReactFlow nodes={[]} edges={[]} defaultViewport={camera && !camera.auto ? { x: camera.x, y: camera.y, zoom: camera.zoom } : undefined} minZoom={ZOOM.least} maxZoom={ZOOM.most} panOnDrag={[0, 1]} selectionKeyCode={null} deleteKeyCode={null} multiSelectionKeyCode={null} panActivationKeyCode={null} disableKeyboardA11y zoomOnDoubleClick={false}
        nodesFocusable={false} edgesFocusable={false} proOptions={{ hideAttribution: true }} onPaneClick={(e) => { if (e.detail < 2) onNothing(); }}
        onMove={(_e, v) => { const s = zoomStep(v.zoom); if (s !== step) setStep(s); }} onMoveEnd={(e) => { if (e) { taken(); tell(); } }}>
        {draw && <ViewportPortal>
          <svg aria-hidden className="av-ground" width="1" height="1">
            <Plates world={world} scene={scene} view={view} />
            <Shadows world={drawing} view={view} lit={light} />
          </svg>
          <svg aria-hidden className={cx("av-routes", lines.length > FADE_LIMIT && "is-dense")} width="1" height="1" style={{ transform: turnFrom ? `matrix(${view.groundFrom(turnFrom).join(",")},0,0)` : undefined }}>
            <Lines world={world} lines={lines} routes={routes} shared={shared} view={turnFrom ?? view} lit={quiet && !lit?.way ? undefined : light} onPoint={pointLine} onPick={pickLine} />
          </svg>
          {moving && <Dots lines={lines} routes={routes} view={view} lit={lit} away={turning} hold={hold} />}
          <svg aria-hidden className="av-blocks" width="1" height="1"><Blocks world={drawing} view={view} prefix={prefix} selected={selected?.item} lit={light} onPoint={point} onPick={pick} /></svg>
          <div className="av-tags">
            <Titles world={world} scene={scene} view={view} step={step} onCollapse={onCollapse} />
            <Labels world={world} view={view} step={step} few={few} selected={selected?.item} current={stop} lit={light} near={pointed.item ? new Set([pointed.item]) : undefined} describe={describe} onPoint={point} onPick={pick} onFocus={setCurrent} />
            <Chips chips={chips} bad={wrong} />
          </div>
        </ViewportPortal>}
      </ReactFlow>
    </div>
  );
}
