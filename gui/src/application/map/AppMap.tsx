import { CircleHelp, Maximize, SlidersHorizontal } from "lucide-react";
import { memo, startTransition, useCallback, useDeferredValue, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type Ref } from "react";
import type { App, AppNode, Selection } from "../model";
import type { Highlight } from "../shared/highlight";
import { cx, IconButton, openMenu, Segmented, type MenuItem } from "../shared/kit";
import { causeOf, count, countOf, describe, isFailing, sentence, troubles } from "../shared/words";
import { usePanelDocument } from "../visibility";
import { Canvas, type CanvasHandle } from "./Canvas";
import { HOME, isFlat, type Camera } from "./camera";
import { firstLayout, isBusy, MOST_LINES, NARROW, shownLines } from "./density";
import type { Angle } from "./geometry";
import type { Lit } from "./Ground";
import { Key } from "./Key";
import { hasGaps, settle, tidy } from "./layout";
import { List, rowId } from "./List";
import { lineOf, litBy, lookAt, pickedEdges, type Look } from "./look";
import { restore, type MapMemory } from "./memory";
import { forMap, prepare, type Item, type Line } from "./prepare";
import { Router, routingKey } from "./routing";
import { search } from "./search";
import { layout, type Places } from "./world";
import "./style.css";

export interface MapHandle {
  /** Brings what is selected into view, also when it was already: once the
   * details have opened, so that they do not cover it. */
  goTo: (id: string) => void;
  /** Moves the keyboard to a node, or to the map or the list. */
  focus: (id?: string) => void;
}

export interface AppMapProps {
  app: App;
  view: "map" | "list";
  /** What the reader searches for: the rest steps back, or leaves the list. */
  query?: string;
  selection: Selection;
  /** For a line that stands for several connections, `among` has all of them. */
  onSelect: (s: Selection, among?: string[]) => void;
  /** Details are open beside it: the map keeps what they are about in view. */
  details?: boolean;
  /** The way of a request that is looked at. */
  path?: Highlight;
  /** False while nobody can see it: nothing moves then. */
  visible?: boolean;
  /** Full-size details cover the map, but keep its element and camera. */
  covered?: boolean;
  /** It is how things were, not how they are: grey, and nothing moves. */
  stale?: boolean;
  /** Collection is an instance setting, independent of map preferences. */
  collecting?: { on: boolean; busy?: boolean; turn: (on: boolean) => void };
  /** Read once, when it appears. */
  memory?: MapMemory;
  onMemory?: (m: MapMemory) => void;
  ref?: Ref<MapHandle>;
}

/** For how long the lines may be worked out at a time, in ms. */
const SLICE = 10;
/** At this many nodes, split up the initial drawing and live updates. */
const LARGE = 40;

// The watch is synchronous. Let React yield while painting a large new
// sample. Keep selections and controls immediate. The parent keys this
// component by instance so no picture can cross an instance change.
export function AppMap(props: AppMapProps) {
  const defer = props.view === "map" && props.app.nodes.length >= LARGE && props.visible !== false && !props.stale && props.collecting?.on;
  const sample = useDeferredValue(defer ? props.app : undefined);
  return <MapView {...props} app={defer && sample ? sample : props.app} />;
}

// A burst of logs in the details must not redraw the map or every list row.
const MapView = memo(function MapView({ app, view, query = "", selection, onSelect, details = false, path, visible = true, covered, stale = false, collecting, memory: saved, onMemory, ref }: AppMapProps) {
  const [before] = useState(() => restore(saved));
  const doc = usePanelDocument();
  const root = useRef<HTMLDivElement>(null), canvas = useRef<CanvasHandle>(null);
  // Only the first real size and a change to or from narrow re-render: dragging the panel's edge is the canvas's own affair.
  const panel = useRef({ w: 0, h: 0 }), [shape, setShape] = useState<"narrow" | "wide">();
  useLayoutEffect(() => {
    if (!visible) { setShape(undefined); return; }
    const el = root.current!, Observer = el.ownerDocument.defaultView?.ResizeObserver ?? ResizeObserver;
    const watch = new Observer(([e]) => {
      const w = e!.contentRect.width, h = e!.contentRect.height;
      if (!w || !h) return;
      panel.current = { w, h };
      setShape(w < NARROW ? "narrow" : "wide");
    });
    watch.observe(el);
    return () => watch.disconnect();
  }, [visible, doc]);
  const [plumbing, setPlumbing] = useState(before.plumbing ?? false);
  const [all, setAll] = useState(before.lines), [key, setKey] = useState(false);
  const [angle, setAngle] = useState<Angle>(before.camera ?? HOME), [pointed, setPointed] = useState<{ item?: string; line?: string }>({});

  // ---- where everything stands ----------------------------------------------------
  const edge = selection?.type === "edge" ? selection.id : undefined;
  const model = useMemo(() => forMap(app, plumbing, edge, path?.edges), [app, plumbing, edge, path?.edges]);
  const open = useMemo(() => prepare(model), [model]);
  const [closed, setClosed] = useState<ReadonlySet<string> | undefined>(() => before.collapsed && new Set(before.collapsed));
  const kept = useRef<Places | undefined>(before.places), wide = () => panel.current.w / Math.max(100, panel.current.h);
  const showing = visible && view === "map" && !!shape;
  // Let the first search finish through live updates. settle() adds any
  // arrivals to those places, just as it does for a restored map.
  useLayoutEffect(() => {
    if (!showing || covered || closed) return;
    const { w, h } = panel.current;
    const install = (first: ReturnType<typeof firstLayout>) => {
      kept.current ??= first.places;
      setClosed(first.closed);
    };
    // On a fresh map, trying the shapes of several large projects can tie up
    // the window for over 100 ms. Only the first arrangement needs that search.
    const here = () => install(firstLayout(open, w, h));
    if (w < NARROW || open.groups.length < 2 || open.items.length < 12) return here();
    let worker: Worker;
    try {
      worker = new Worker(new URL("./first.worker.ts", import.meta.url), { type: "module" });
    } catch {
      return here();
    }
    worker.onmessage = (e: MessageEvent<ReturnType<typeof firstLayout>>) => install(e.data);
    worker.onerror = here;
    worker.postMessage({ scene: open, w, h });
    return () => worker.terminate();
  }, [showing, shape, closed, covered]);
  const scene = useMemo(() => closed?.size ? prepare(model, closed) : open, [model, open, closed]);
  const places = useMemo(() => showing && closed ? settle(scene, kept.current, wide()) : undefined, [scene, showing, closed]);
  const world = useMemo(() => (places ? layout(scene, places) : undefined), [scene, places]);
  /** What to go to once the groups have opened or closed: the keyboard to the
   * first, and all of it in view. */
  const next = useRef<{ focus?: string; show?: string[] }>(undefined);
  const change = useCallback((groups: ReadonlySet<string>, again = false) => {
    if (again) kept.current = tidy(prepare(model, groups), wide(), kept.current);
    setClosed(new Set(groups));
  }, [model]);
  const collapse = useCallback((group: string, focus = true) => {
    const groups = new Set(closed), inside = open.items.filter((i) => i.group === group), opens = groups.delete(group);
    if (!opens) groups.add(group);
    const first = opens ? inside.find((i) => i.trouble) ?? inside[0] : inside[0], all = root.current!.ownerDocument.activeElement;
    next.current = { focus: focus && root.current!.contains(all) ? first?.id : undefined, show: opens && panel.current.w < NARROW ? inside.map((i) => i.id) : undefined };
    change(groups);
  }, [closed, open, change]);
  useEffect(() => {
    const to = next.current;
    next.current = undefined;
    if (to?.show?.length) canvas.current?.show(to.show);
    if (to?.focus) canvas.current?.focus(scene.itemOf.get(to.focus));
  }, [world, scene]);

  const memory = useRef<MapMemory>(before), save = useRef(onMemory);
  save.current = onMemory;
  const remember = useCallback((m: MapMemory) => {
    memory.current = { ...memory.current, ...m };
    save.current?.(memory.current);
  }, []);
  useLayoutEffect(() => {
    if (!places || !closed) return;
    kept.current = places;
    const previous = memory.current;
    if (previous.places === places && previous.lines === all && previous.plumbing === plumbing && previous.collapsed?.length === closed.size && previous.collapsed.every((id) => closed.has(id))) return;
    remember({ places, collapsed: [...closed], lines: all, plumbing });
  }, [places, closed, all, plumbing, remember]);
  const onCamera = useCallback((camera: Camera) => {
    const last = memory.current.camera;
    if (last && last.auto === camera.auto && last.pitch === camera.pitch && last.yaw === camera.yaw
      && (camera.auto || (last.x === camera.x && last.y === camera.y && last.zoom === camera.zoom))) return;
    remember({ camera });
  }, [remember]);

  // ---- what is selected, and what that lights up -------------------------------------
  const selected = useMemo(() => {
    if (path?.focus) return { item: scene.itemOf.get(path.focus) };
    if (selection?.type === "node") return { item: scene.itemOf.get(selection.id) };
    if (selection?.type === "edge") return { line: lineOf(scene, selection.id)?.id };
    return undefined;
  }, [selection, path, scene]);
  // Reveal all hops when opening a trace. A sidebar with the details over
  // the map keeps its column of groups. A manual collapse then stays put.
  const reveal = path?.nodes ?? (selection?.type === "node" ? [selection.id] : []);
  useEffect(() => {
    if (!showing || shape === "narrow" || !closed?.size || !reveal.length) return;
    const nodes = new Set(reveal), groups = new Set(closed);
    for (const i of open.items) if (nodes.has(i.id)) groups.delete(i.group);
    if (groups.size !== closed.size) change(groups);
  }, [showing, shape, !!closed, selection?.id, JSON.stringify(reveal)]);
  const found = useMemo(() => search(app, query), [query, app]);
  const lit = useMemo((): Lit | undefined => {
    const by = litBy(scene, selected, path, plumbing);
    if (!found?.length || path) return by;
    const items = new Set(found.flatMap((n) => scene.itemOf.get(n.id) ?? []));
    return { items, lines: new Set(scene.lines.filter((l) => items.has(l.from) && items.has(l.to)).map((l) => l.id)) };
  }, [scene, selected, path, found, plumbing]);
  const [asked, setAsked] = useState(0);
  const look = useMemo((): Look | undefined => (details && world ? { key: [selection?.type, selection?.id, selected?.item, selected?.line, !!path, asked].join(" "), ...lookAt(scene, selection, selected, path, lit) } : undefined), [details, !!world, scene, selection, selected, path, lit, asked]);

  // ---- lines ---------------------------------------------------------------------------
  const own = scene.lines, carpet = own.length > MOST_LINES;
  const busy = useMemo(() => !!world && isBusy(scene, world, plumbing), [scene, world, plumbing]), quiet = carpet || (all ? all === "pointed" : busy);
  const lines = useMemo(() => shownLines(own, quiet, pointed, lit?.lines), [own, quiet, lit, quiet && pointed]);
  const router = useRef<Router>(undefined);
  router.current ??= new Router();
  // Give the browser a turn between sizing the viewport, laying out a
  // large set of blocks and allocating the first routing grid.
  const [pass, setPass] = useState<"viewport" | "blocks" | "lines">("viewport");
  const phase = world && world.nodes.length >= LARGE ? pass : "lines";
  useLayoutEffect(() => {
    if (!world) { setPass("viewport"); return; }
    if (phase === "lines") { setPass("lines"); return; }
    const win = root.current!.ownerDocument.defaultView!;
    const timer = win.setTimeout(() => setPass(phase === "viewport" ? "blocks" : "lines"), 0);
    return () => win.clearTimeout(timer);
  }, [doc, !!world, phase]);
  const roads = useMemo(() => world && phase === "lines" && routingKey(world, lines), [world, lines, phase]);
  const lanes = useMemo(() => lines.map((l) => Number(isFailing(l))).join(""), [lines]);
  const first = useMemo(() => ({
    lanes,
    routes: new Map(world && roads ? router.current!.route(world, lines, SLICE).map((r) => [r.id, r]) : []),
  }), [roads]);
  const [progress, setProgress] = useState<typeof first & { first: typeof first }>();
  const { routes, lanes: drawnLanes } = progress?.first === first ? progress : first;
  // Show a fresh failure rate immediately. If a line now needs a separate
  // lane, route it in the next task. Batch new lines so we needn't redraw
  // every crossing and label as each individual path arrives.
  useLayoutEffect(() => {
    const work = router.current!;
    if (!world || !roads || (!work.left && lanes === drawnLanes)) return;
    const win = root.current!.ownerDocument.defaultView!;
    let drawn = routes.size;
    const next = () => {
      const paths = work.route(world, lines, SLICE);
      if (!work.left || paths.length >= drawn + 24) {
        drawn = paths.length;
        setProgress({ first, lanes, routes: new Map(paths.map((r) => [r.id, r])) });
      }
      if (work.left) timer = win.setTimeout(next, 0);
    };
    let timer = win.setTimeout(next, 0);
    return () => win.clearTimeout(timer);
  }, [doc, first, lanes]);

  // ---- picking ---------------------------------------------------------------------------
  const pick = useCallback((i: Item) => (i.node ? onSelect({ type: "node", id: i.node.id }) : collapse(i.group)), [onSelect, collapse]);
  const pickLine = useCallback((picked: readonly Line[]) => {
    const edges = pickedEdges(picked, path);
    onSelect({ type: "edge", id: edges[0]!.id }, edges.length > 1 ? edges.map((e) => e.id) : undefined);
  }, [onSelect, path]);
  const nothing = useCallback(() => onSelect(undefined), [onSelect]);
  const say = useCallback((i: Item) => (i.node ? describe(i.node, app) : `${i.name}, a collapsed group. ${countOf(i.members!)}. Opens on Enter`), [app]);
  const sayNode = useCallback((n: AppNode) => describe(n, app), [app]);
  useImperativeHandle(ref, () => ({
    goTo: (id) => {
      setAsked((n) => n + 1);
      root.current?.querySelector(`[data-row="${CSS.escape(rowId(id, true))}"], [data-row="${CSS.escape(rowId(id))}"]`)?.scrollIntoView({ block: "nearest" });
    },
    focus: (id) => {
      const same = root.current?.querySelector<HTMLElement>('.av-row[tabindex="0"]'), row = id && (same?.dataset["row"] === rowId(id, true) ? same : root.current?.querySelector<HTMLElement>(`[data-row="${CSS.escape(rowId(id))}"]`));
      if (row) row.focus();
      else if (canvas.current) canvas.current.focus(id && scene.itemOf.get(id));
      else root.current?.querySelector<HTMLElement>(".av-row")?.focus();
    },
  }), [scene]);
  useEffect(() => setPointed({}), [view, visible]);

  const gaps = !!places && hasGaps(scene, places);
  const options = (): MenuItem[] => [
    ...(own.length || app.edges.some((e) => e.plumbing) ? [
      { heading: "Lines" },
      // Cached paths can all come back at once. Let React yield between
      // drawing them and handling the next click, even on the second opening.
      { label: "Show every line", checked: !quiet, disabled: carpet, tip: carpet ? `There are ${own.length}, too many to follow. Collapse groups, or point at a block to see its lines` : undefined, run: () => startTransition(() => setAll(quiet ? "all" : "pointed")) },
      ...(app.edges.some((e) => e.plumbing) ? [{ label: "Show connections that carry telemetry", checked: plumbing, run: () => setPlumbing(!plumbing) }] : []),
    ] : []),
    ...(collecting ? [
      { heading: "Telemetry" },
      { label: "Collect it from this instance", checked: collecting.on, disabled: collecting.busy || stale, tip: "Fleet begins when this panel is first opened, and goes on while it is closed", run: () => collecting.turn(!collecting.on) },
    ] : []),
    { heading: "Groups" },
    ...(scene.groups.length ? [{ label: closed?.size ? "Open every group" : "Collapse every group", run: () => change(closed?.size ? new Set() : new Set(open.groups.map((g) => g.id)), true) }] : []),
    { label: gaps ? "Tidy up, closing the gaps" : "Tidy up", run: () => change(closed ?? new Set(), true) },
  ];

  return (
    <div ref={root} className={cx("av-map", shape === "narrow" && "is-narrow", stale && "is-stale", key && view === "map" && "has-key")}>
      {view === "list" ? (
        <List scene={open} found={found} selected={selection?.type === "node" ? selection.id : undefined} describe={sayNode} onPick={(n) => onSelect({ type: "node", id: n.id })} />
      ) : world && (
        <>
          <div className="av-field">
            <Canvas ref={canvas} draw={phase !== "viewport"} scene={scene} world={world} lines={lines} routes={routes} selected={selected} lit={lit} look={look} quiet={quiet} still={!visible || !!covered || stale} stale={stale} camera={memory.current.camera} onCamera={onCamera} onAngle={setAngle} describe={say}
              onItem={pick} onLine={pickLine} onNothing={nothing} onCollapse={collapse} onPoint={setPointed} pointed={pointed} />
            <div className="av-tools" role="toolbar" aria-label="The map">
              <Segmented label="Map angle" value={isFlat(angle) ? "flat" : "3d"} onChange={(v) => canvas.current?.flat(v === "flat")} options={[{ value: "3d", label: "3D", tip: "Tilted\nTurn it by dragging with the right button, or with Shift" }, { value: "flat", label: "Flat", tip: "From straight above" }]} />
              <IconButton size="sm" tip="Fit the map to the panel" icon={<Maximize size={14} />} onClick={() => canvas.current?.fit()} />
              <IconButton size="sm" tip="What the map shows" aria-haspopup="menu" className={cx(gaps && "av-has-gaps")} icon={<SlidersHorizontal size={14} />} onClick={(e) => openMenu(e.currentTarget, options())} />
              <IconButton size="sm" tip="What the signs mean" active={key} aria-pressed={key} icon={<CircleHelp size={14} />} onClick={() => setKey(!key)} />
            </div>
            {found ? <p className="av-hint" role="status">{found.length ? `${found.length} found. Enter goes to ${found.length === 1 ? "it" : "the next"}` : `Nothing matches "${query.trim()}". Clear the search to see everything.`}</p>
              : quiet && all !== "pointed" && !pointed.item && !lit && <p className="av-hint">{count(own.length, "connection")}. Point at a block to see its lines.</p>}
          </div>
          {key && <Key scene={open} onClose={() => setKey(false)} />}
        </>
      )}
      <News app={app} />
    </div>
  );
});

/** Tells a screen reader of what has begun to go wrong, once. */
function News({ app }: { app: App }) {
  const known = useRef<ReadonlyMap<string, string>>(undefined), [text, setText] = useState("");
  useEffect(() => {
    const now = troubles(app), old = known.current, fresh = app.nodes.filter((n) => now.has(n.id) && old?.get(n.id) !== now.get(n.id));
    known.current = now;
    if (fresh.length) setText(fresh.map((n) => `${n.name}: ${n.reason && now.get(n.id) !== "called" ? sentence(n.reason) : causeOf(n, now.get(n.id))}`).join(". "));
    // Retire resolved warnings, so the same failure can be announced again.
    else if (old && old.size > now.size) setText("");
  }, [app]);
  return <p className="av-said" aria-live="polite">{text}</p>;
}
