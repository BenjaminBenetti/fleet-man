// Instance picker, status counts, search and details around the map.
import { Cloud, CloudOff, Container, List as ListIcon, Lock, Map as MapIcon, Radio, RefreshCw, ScrollText, TriangleAlert, Unplug, Waypoints } from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Beside, Detail, type DetailActions } from "./detail";
import { mergeLogs, useHistory } from "./history";
import { AppMap, NARROW, search, type MapHandle, type MapMemory } from "./map";
import type { AppNode, Selection } from "./model";
import type { Live } from "./streams";
import { Banner } from "./panel/Banner";
import { InstancePicker, type InstanceChoice } from "./panel/InstancePicker";
import { notices, type Notice } from "./panel/notices";
import { SituationView, type SituationActions } from "./panel/SituationView";
import type { Situation } from "./panel/situation";
import { cleanText } from "./shared/clean";
import { useColors } from "./shared/colors";
import { Find } from "./shared/Find";
import type { Highlight } from "./shared/highlight";
import { Button, cx, IconButton, notify, openMenu, Segmented, Spinner } from "./shared/kit";
import { Mark } from "./shared/marks";
import { steady, type Fall } from "./shared/steady";
import { clock, short, STATE, tally, troubles } from "./shared/words";
import "./shared/shared.css";
import "./panel/panel.css";

export interface PanelActions extends DetailActions, SituationActions {
  again(): void;
  toggleContext(context: string): void;
  onLogs(ids: readonly string[]): void;
  retryLogs(): void;
}

interface Props {
  instances: readonly InstanceChoice[];
  at: string;
  onInstance(key: string): void;
  live: Live;
  actions: PanelActions;
  visible: boolean;
  remote?: boolean;
  situation?: Situation;
  memory?: MapMemory;
  onMemory(memory: MapMemory): void;
}

type View = "map" | "list";
type Whole = "logs" | "traces";
/** Switching to another instance keeps this one's search and selection. */
interface Kept {
  selection?: Selection;
  among?: string[];
  whole?: Whole;
  views: { narrow: View; wide: View };
  query: string;
  expanded?: boolean;
  hidden: readonly string[];
}
const FRESH: Kept = { views: { narrow: "list", wide: "map" }, query: "", hidden: [] };

export function Panel({ instances, at: chosen, onInstance, live, actions, visible, remote, situation, memory, onMemory }: Props) {
  // A rebuilt instance may reuse every service name. Keep the saved layout
  // by name, but scope open details and remembered failures to the container.
  const targets = useMemo(() => new Map(instances.map((i) => [i.key, JSON.stringify([i.key, i.containerId])])), [instances]);
  const at = targets.get(chosen) ?? "";
  const find = useRef<HTMLInputElement>(null);
  const root = useRef<HTMLDivElement>(null), colors = useColors(root), map = useRef<MapHandle>(null);
  const [width, setWidth] = useState<"narrow" | "wide">("wide");
  useLayoutEffect(() => {
    const look = () => root.current!.clientWidth && setWidth(root.current!.clientWidth < NARROW ? "narrow" : "wide");
    const watch = new ResizeObserver(look);
    watch.observe(root.current!);
    look();
    return () => watch.disconnect();
  }, []);

  const [time, setTime] = useState(Date.now);
  const running = visible && !situation && !live.lost && !live.trying && live.sources.helper === "ready";
  useEffect(() => {
    if (!running) return;
    setTime(Date.now());
    const timer = setInterval(() => setTime(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [running, at]);
  const now = live.lost ?? time;
  const falls = useRef(new Map<string, ReadonlyMap<string, Fall>>());
  const app = useMemo(() => {
    const started = Object.keys(live.busy).filter((id) => live.busy[id] === "Starting" || live.busy[id] === "Restarting");
    const s = steady(live.app, now, falls.current.get(at) ?? new Map(), new Set(started));
    if (live.sources.helper === "ready") falls.current.set(at, s.falls);
    return s.app;
  }, [at, live.app, live.busy, live.sources.helper, now]);

  const [all, setAll] = useState<Readonly<Record<string, Kept>>>({}), mine = all[at] ?? FRESH;
  useEffect(() => {
    const present = new Set(targets.values());
    for (const key of falls.current.keys()) if (!present.has(key)) falls.current.delete(key);
    setAll((prev) => {
      if (Object.keys(prev).every((key) => present.has(key))) return prev;
      return Object.fromEntries(Object.entries(prev).filter(([key]) => present.has(key)));
    });
  }, [targets]);
  const change = useCallback((c: Partial<Kept>) => setAll((a) => ({ ...a, [at]: { ...(a[at] ?? FRESH), ...c } })), [at]);
  const { selection, whole, query } = mine, view = mine.views[width], open = !!selection || !!whole;
  const traceId = selection?.type === "trace" ? selection.id : undefined;
  const [route, setRoute] = useState<{ at: string; traceId: string; path: Highlight }>();
  const onHighlight = useCallback((path?: Highlight) => {
    setRoute(path && traceId ? { at, traceId, path } : undefined);
  }, [at, traceId]);
  // ---- opening and closing --------------------------------------------------------------
  /** Who had the keyboard before the details opened. */
  const opener = useRef<{ el: HTMLElement | null; node?: string }>(undefined);
  const opens = (node?: string) => { if (!open) opener.current = { el: root.current!.ownerDocument.activeElement as HTMLElement | null, node }; else if (opener.current && node) opener.current = { el: null, node }; };
  // A choice on the map or in the list is a new beginning, and ends a search on the map.
  const pick = (s: Selection, among?: string[]) => {
    if (!s) return open && close(false);
    opens(s.type === "node" ? s.id : undefined);
    change({ selection: s, among, whole: undefined, ...(view === "map" && { query: "" }) });
  };
  const picked = useRef(pick);
  picked.current = pick;
  const onSelect = useCallback((s: Selection, among?: string[]) => void picked.current(s, among), []);
  const back = useRef<{ el: HTMLElement | null; node?: string }>(undefined);
  const close = (focus = true) => {
    if (focus) back.current = { el: opener.current?.el ?? null, node: opener.current?.node ?? (selection?.type === "node" ? selection.id : undefined) };
    opener.current = undefined;
    change({ selection: undefined, among: undefined, whole: undefined, expanded: false });
  };
  const closed = useRef(close);
  closed.current = close;
  const onClose = useCallback(() => closed.current(), []);
  // The keyboard goes back to where it came from, once the map can take it again.
  useEffect(() => {
    const to = back.current;
    back.current = undefined;
    if (!to || open) return;
    if (to.el?.isConnected && to.el !== to.el.ownerDocument.body && !to.el.closest("[inert]") && root.current!.contains(to.el)) to.el.focus({ preventScroll: true });
    else map.current?.focus(to.node);
  }, [open]);
  const showWhole = (what: Whole) => {
    if (whole === what && !selection) return close();
    opens();
    change({ selection: undefined, among: undefined, whole: what });
  };
  const goTo = (id: string) => { opens(id); change({ selection: { type: "node", id }, among: undefined, whole: undefined, expanded: false }); map.current?.goTo(id); };

  // ---- counting and finding --------------------------------------------------------------
  const counts = useMemo(() => tally(app.nodes), [app]), wrong = useMemo(() => troubles(app), [app]);
  /** The next one in a state, after the one that is open. */
  const nextIn = (nodes: readonly AppNode[]) => {
    const order = [...nodes].sort((a, b) => Number(wrong.has(b.id)) - Number(wrong.has(a.id)));
    goTo(order[(order.findIndex((n) => selection?.type === "node" && n.id === selection.id) + 1) % order.length]!.id);
  };
  const found = useMemo(() => search(app, query), [app, query]), foundAt = found && selection?.type === "node" ? found.findIndex((n) => n.id === selection.id) : -1;
  const walk = (by: 1 | -1) => { if (found?.length) goTo(found[(foundAt < 0 && by < 0 ? found.length - 1 : foundAt + by + found.length) % found.length]!.id); };

  // ---- what is missing --------------------------------------------------------------------
  const { telemetry, standIn } = live.sources;
  const collect = actions.collectTelemetry;
  const collecting = useMemo(() => collect && { on: telemetry !== "off", turn: collect, busy: live.changingTelemetry },
    [collect, telemetry, live.changingTelemetry]);
  const last = useRef<{ at: string; telemetry: typeof telemetry; standIn?: string }>(undefined);
  useEffect(() => {
    const prev = last.current;
    last.current = running && telemetry ? { at, telemetry, standIn } : undefined;
    if (!running || prev?.at !== at || telemetry !== "receiving") return;
    if (prev.standIn && !standIn) notify("info", `Fleet made way at ${prev.standIn}. Telemetry collection stays on.`);
    else if (prev.telemetry === "none-seen") notify("success", "Receiving telemetry. Lines get their numbers as calls are seen");
  }, [at, running, telemetry, standIn]);

  // A one-service trace has no edge. Check the history before saying there
  // are no traces, including when logs are the only signal coming in.
  const probe = useHistory(live.sources.hasTraces === undefined && telemetry === "receiving" && app.nodes.length > 1 && !standIn &&
    !app.edges.some((e) => e.source === "traces") ? { limit: 1 } : undefined);
  const hasTraces = probe.loading || !!probe.error || !!probe.traces.length;
  const told = useMemo(() => notices(app, live.sources, { busy: live.busy, hasTraces, remote }), [app, live.sources, live.busy, hasTraces, remote]);
  // One that was hidden is shown again when its cause comes back.
  useEffect(() => {
    const still = mine.hidden.filter((id) => told.some((n) => n.id === id));
    if (still.length < mine.hidden.length && !live.lost) change({ hidden: still });
  }, [told, mine.hidden, change, live.lost]);
  // Keep the last good picture during a reconnect. Commands need fresh data.
  const since = useRef<{ at: string; time: number }>(undefined);
  if (live.sources.helper === "ready" && !live.trying) since.current = undefined;
  else if (since.current?.at !== at) since.current = { at, time: now };
  const halted = live.lost ? { at: live.lost, why: "no connection" }
    : since.current && { at: since.current.time, why: live.trying ? "refreshing" : "Fleet's helper is not running" };
  const showNotices = told.filter((n) => (!situation || (situation.state === "nothing-running" && n.about !== "helper")
    || (situation.state === "denied" && n.about === "cluster"))
    && (n.stays || !mine.hidden.includes(n.id))).slice(0, 2);

  // SDK logs and console tails overlap. Keep the live copies and add the SDK
  // records, even for services with no Docker log stream.
  const { logNodes } = live;
  const history = useHistory(logNodes.length ? { kind: "logs", nodes: logNodes.length <= 256 ? logNodes : undefined } : undefined);
  const logs = useMemo(() => {
    if (logNodes.length <= 256) return mergeLogs(live.logs, history.lines);
    const wanted = new Set(logNodes);
    return mergeLogs(live.logs, history.lines.filter((l) => wanted.has(l.node)));
  }, [live.logs, history.lines, logNodes]);
  const body = (
    <Beside open={open} expanded={!!mine.expanded} map={(covered) =>
      <AppMap key={at} ref={map} app={app} view={view} query={query} selection={selection} onSelect={onSelect} details={open} visible={visible} covered={covered} stale={!!halted}
        path={route?.at === at && route.traceId === traceId ? route.path : undefined} collecting={collecting} memory={memory} onMemory={onMemory} />
    }>
      {(mode) => (
        <Detail key={at} mode={mode} expanded={mine.expanded} onExpand={(expanded) => change({ expanded })} app={app}
          logs={logs} onLogs={actions.onLogs} loadingLogs={live.loadingLogs || history.loading} pollingLogs={live.pollingLogs}
          logError={live.logError ?? history.error} retryLogs={live.logError ? actions.retryLogs : history.retry}
          droppedLogs={live.droppedLogs} now={now} selection={selection} among={mine.among} sources={live.sources}
          whole={whole} onWhole={(w) => change({ whole: w })} onHighlight={onHighlight}
          onSelect={(s) => change({ selection: s, among: s?.type === "trace" || (s?.type === "edge" && mine.among?.includes(s.id)) ? mine.among : undefined, ...(!s && { whole: "traces" as const }) })}
          onClose={onClose} actions={actions} busy={live.busy} forwards={live.forwards} halted={halted} />
      )}
    </Beside>
  );

  return (
    <div ref={root} className={cx("av-panel", open && !situation && "is-open")} style={colors as React.CSSProperties} onKeyDown={(e) => {
      if (e.defaultPrevented || situation) return;
      if (e.key === "/" && !e.ctrlKey && !e.metaKey && !e.altKey && find.current?.offsetWidth && !(e.target as HTMLElement).closest("input, textarea, [contenteditable]")) {
        e.preventDefault();
        find.current.select();
        return;
      }
      if (e.key !== "Escape" || !open) return;
      e.preventDefault();
      close();
    }}>
      <header className={cx("av-p-head", query && "is-finding")}>
        <InstancePicker instances={instances} at={chosen} onPick={onInstance} />
        <Contexts live={live} toggle={actions.toggleContext} />
        {!situation && (
          <>
            <div className="av-p-counts" role="group" aria-label={`${counts.reduce((n, c) => n + c.nodes.length, 0)} containers`}>
              {counts.map(({ state, nodes }) => {
                const words = `${nodes.length} ${STATE[state].word.toLowerCase()}`, bad = nodes.some((n) => wrong.has(n.id));
                return state === "running"
                  ? <span key={state} className="av-p-count is-running" role="img" aria-label={words}><Mark state={state} size={11} /><b>{nodes.length}</b><span>running</span></span>
                  : <button key={state} type="button" className={cx("av-p-count", `is-${state}`, bad && "is-bad")} aria-label={`${words}. Go to ${nodes.length === 1 ? "it" : "the next one"}`} data-tip={`${words}: ${short(nodes.map((n) => n.name), 6)}\nClick to go to ${nodes.length === 1 ? "it" : "the next one"}`} onClick={() => nextIn(nodes)}><Mark state={state} size={11} /><b>{nodes.length}</b><span>{STATE[state].word.toLowerCase()}</span></button>;
              })}
            </div>
            <div className="av-p-tools">
              <Find ref={find} value={query} onValue={(q) => change({ query: q, expanded: false })} label="Find a container" hint="Find" note={found && (!found.length ? "No match" : foundAt < 0 ? String(found.length) : `${foundAt + 1} of ${found.length}`)} onKeyDown={(e) => {
                if (e.key === "Enter" && query) walk(e.shiftKey ? -1 : 1);
                if (e.key === "ArrowDown") {
                  e.preventDefault();
                  map.current?.focus();
                }
              }} />
              {app.nodes.some((n) => actions.can?.(n.id, "logs")) && (
                <WholeButton on={!selection && whole === "logs"} icon={<ScrollText size={14} />} label="Logs" tip="The logs of every container" onClick={() => showWhole("logs")} />
              )}
              {telemetry && (
                <WholeButton on={!selection && whole === "traces"} icon={<Waypoints size={14} />} label="Traces" tip="The traces of the whole application" onClick={() => showWhole("traces")} />
              )}
              <Segmented label="Application view" value={view} onChange={(v) => change({ expanded: false, views: { ...mine.views, [width]: v } })} options={[
                { value: "map", label: <><MapIcon size={14} role="img" aria-label="Map" /><span aria-hidden>Map</span></>, tip: "Map" },
                { value: "list", label: <><ListIcon size={14} role="img" aria-label="List" /><span aria-hidden>List</span></>, tip: "List" },
              ]} />
            </div>
          </>
        )}
      </header>
      <div className="av-p-body">
        {!situation && live.lost ? (
          <Banner tone="warning" icon={<Unplug size={15} aria-hidden />} action={<Button size="sm" busy={live.trying} icon={<RefreshCw size={13} />} onClick={actions.again}>Try now</Button>}>
            <b>The connection to Fleet is lost.</b> This is how it was at {clock(live.lost)}. Fleet keeps trying.
          </Banner>
        ) : !situation && live.trying && halted ? (
          <Banner tone="info" icon={<Spinner />}>
            <b>Refreshing.</b> Showing the last update from {clock(halted.at)}.
          </Banner>
        ) : showNotices.map((n) => {
          const { action } = n;
          const button = action?.id === "retry-helper" ? <Button size="sm" busy={live.trying} onClick={actions.again}>{action.label}</Button>
            : (action?.id === "collect" || action?.id === "stop-collecting") && collect ? (
              <Button size="sm" variant={action.id === "collect" ? "primary" : "default"} busy={live.changingTelemetry} tip={action.tip}
                onClick={() => collect(action.id === "collect")}>{action.label}</Button>
            )
            : action?.id === "start-cluster" && actions.startCluster && (
              <Button size="sm" disabled={!!halted} onClick={() => actions.startCluster!(action.name)}>{action.label}</Button>
            );
          return (
            <Banner key={n.id} tone={n.tone} icon={iconOf(n)} action={button}
              onDismiss={n.stays ? undefined : () => change({ hidden: [...mine.hidden, n.id] })}>
              <b>{n.title}.</b> {n.text}
            </Banner>
          );
        })}
        {situation ? <SituationView of={situation} actions={actions} busy={live.trying || !!Object.keys(live.busy).length} /> : body}
      </div>
    </div>
  );
}

function WholeButton({ on, icon, label, tip, onClick }: { on: boolean; icon: React.ReactNode; label: string; tip: string; onClick: () => void }) {
  return <Button size="sm" variant="ghost" className={cx("av-p-whole", on && "is-on")} aria-pressed={on} aria-label={label} icon={icon} tip={tip} onClick={onClick}>{label}</Button>;
}

function iconOf(n: Notice) {
  if (n.waiting) return <Spinner size={14} />;
  const Icon = n.about === "telemetry" ? Radio : n.about === "cluster" ? CloudOff : n.about === "engine" ? n.id === "denied" ? Lock : Container : TriangleAlert;
  return <Icon size={15} aria-hidden />;
}

function Contexts({ live, toggle }: { live: Live; toggle: (context: string) => void }) {
  const remote = new Map(live.sources.clusters?.filter((c) => c.state === "remote" || live.contexts.includes(c.context)).map((c) => [c.context, c.name]));
  for (const context of live.contexts) if (!remote.has(context)) remote.set(context, cleanText(context));
  if (!remote.size) return null;
  return <IconButton icon={<Cloud size={15} />} tip="Remote Kubernetes contexts" disabled={!!live.lost || live.trying}
    onClick={(e) => openMenu(e.currentTarget, [
      { heading: "Connect to remote contexts" },
      ...[...remote].map(([context, name]) => ({
        label: name, hint: name === context ? undefined : cleanText(context),
        checked: live.contexts.includes(context), run: () => toggle(context),
      })),
    ])} />;
}
