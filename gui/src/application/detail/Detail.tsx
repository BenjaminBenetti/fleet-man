// The panel that opens from the map: a container, a line, a request, or the
// logs and traces of everything.
import { ArrowLeft, ArrowRight, Copy, Maximize2, Minimize2, Play, RotateCw, Route, Shapes, Square, SquareTerminal, Trash2, X } from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { AppNode, Kind, LogLine, Selection, Trace } from "../model";
import { Badge, Boundary, Button, confirm, copyText, cx, IconButton, notify, openMenu, Segmented, Spinner, type MenuItem } from "../shared/kit";
import { mergeLogs, useHistory } from "../history";
import type { Highlight } from "../shared/highlight";
import { Failed, Mark, NodeIcon } from "../shared/marks";
import { nameOf } from "../shared/products";
import { clock, count, isPast, KIND, lasting, ms, sentence, STATE, stateOf, whatIs } from "../shared/words";
import { DetailProvider, huesOf, namesOf, type Detail as Data, type DetailActions, type DetailData, type Place, type Places, type Tab } from "./context";
import { EdgeView } from "./EdgeView";
import { logsFor } from "./lib/logs";
import { origin, spanTree, touched } from "./lib/spans";
import { stopMessage } from "./lib/stop";
import type { Mode } from "./lib/place";
import { logScope, previewLog, subscription, type Scope } from "./lib/scope";
import { Logs, LOG_SETTINGS } from "./Logs";
import { NodeView } from "./NodeView";
import { Nothing, ReadWarning, useKeptFocus } from "./parts";

import { NoTraces, Traces, TRACE_SETTINGS, traceQuery } from "./Traces";
import { TraceView, type TraceTab } from "./Waterfall";

export interface DetailProps extends Omit<DetailData, "actions" | "busy" | "now"> {
  /** No selection opens the logs or traces of the application. */
  selection: Selection;
  onSelect: (s: Selection) => void;
  onClose: () => void;
  /** The connections that run along the clicked line, the one that fails first. */
  among?: readonly string[];
  /** The way of a request to show on the map; undefined takes it away. */
  onHighlight?: (path: Highlight | undefined) => void;
  /** Without a selection: the logs or the traces of everything. */
  whole?: "logs" | "traces";
  onWhole?: (what: "logs" | "traces") => void;
  /** The log streams needed now. An empty list stops them. */
  onLogs?: (ids: readonly string[]) => void;
  actions?: DetailActions;
  busy?: Readonly<Record<string, string>>;
  now?: number;
  mode?: Mode;
  expanded?: boolean;
  onExpand?: (on: boolean) => void;
}

const IDLE = {}, NO_ACTIONS: DetailActions = {}, ALONE: readonly string[] = [];
const keyOf = (s: Selection) => (s ? `${s.type}:${s.id}` : "");

// Outside nodes live only as long as their measured edges. The daemon
// records their public host in the ID, including on older retained spans.
const outsideHost = /^external\/([a-z0-9_][a-z0-9_.-]{0,251}[a-z0-9_])$/;

/** What was selected stays to be read if it disappears from the map. */
function useKept<T>(key: string, value: T | undefined, now: number): { value?: T; gone?: number } {
  const last = useRef<{ key: string; value: T; gone?: number }>(undefined);
  if (value !== undefined) last.current = { key, value };
  else if (last.current?.key === key) last.current.gone ??= now;
  else last.current = undefined;
  return last.current ?? {};
}

export function Detail({
  selection, onSelect, onClose, among = ALONE, onHighlight, whole = "logs", onWhole,
  actions = NO_ACTIONS, busy = IDLE, sources,
  now = Date.now(), mode = "beside", expanded, onExpand, app, forwards, logs, halted, onLogs, loadingLogs, pollingLogs, logError, retryLogs, droppedLogs,
}: DetailProps) {
  const [tab, setTab] = useState<Tab>("overview"), [traceTab, setTraceTab] = useState<TraceTab>("time"), [onMap, setOnMap] = useState(true);
  const [span, setSpan] = useState<{ id: string; asked: number }>();
  /** The way back: what was open before a link in here was followed. */
  const [trail, setTrail] = useState<Place[]>([]);
  const [logSettings, setLogSettings] = useState(LOG_SETTINGS);
  const [traceSettings, setTraceSettings] = useState(TRACE_SETTINGS);
  const [picked, setPicked] = useState<Scope>();
  const [places] = useState<Places>(() => ({ rows: new Map(), logs: new Map() }));
  const key = keyOf(selection);
  const own = useRef(key);
  const brought = useRef<Trace>(undefined);
  const ask = useCallback((id?: string) => setSpan((s) => id ? { id, asked: (s?.asked ?? 0) + 1 } : undefined), []);
  // A choice on the map starts a new trail. A multi-container log belongs
  // to the node which was selected at the time.
  const [subject, setSubject] = useState(key);
  if (subject !== key) {
    setSubject(key);
    if (own.current !== key) {
      brought.current = undefined;
      setPicked(undefined);
      setTrail([]);
      setSpan(undefined);
    }
    own.current = key;
  }

  const nodes = useMemo(() => new Map(app.nodes.map((n) => [n.id, n])), [app.nodes]);
  const edges = useMemo(() => new Map(app.edges.map((e) => [e.id, e])), [app.edges]);
  const { value: n, gone: left } = useKept<AppNode>(key, selection?.type === "node" ? nodes.get(selection.id) : undefined, now);
  const names = useMemo(() => namesOf(app), [app]);
  const current = selection?.type === "edge" ? edges.get(selection.id) : undefined;
  const { value: pair, gone: cut } = useKept(key, current && {
    edge: current, from: names.get(current.from), to: names.get(current.to),
  }, now);
  const edge = pair?.edge;
  const together = useMemo(() => among.flatMap((id) => edges.get(id) ?? []), [among, edges]);

  const traceId = selection?.type === "trace" ? selection.id : undefined;
  const found = useHistory(traceId ? { traceId } : undefined);
  const retained = useHistory(traceId ? { kind: "logs", traceId } : undefined);
  const kept = traceId ? found.traces.find((t) => t.id === traceId && !t.moreSpans) : undefined;
  // Once the lookup succeeds, keep that version even if the trace expires.
  // The copy brought along from the list can be missing late SDK batches.
  if (kept) brought.current = undefined;
  const broughtHere = traceId && brought.current?.id === traceId && !brought.current.moreSpans ? brought.current : undefined;
  const { value: trace } = useKept(key, kept ?? broughtHere, now);
  const failure = useMemo(() => trace?.error ? origin(spanTree(trace.spans)) : undefined, [trace]);
  const traceLogs = useMemo(() => traceId ? mergeLogs(logsFor(logs, traceId), logsFor(retained.lines, traceId)) : undefined,
    [logs, retained.lines, traceId]);

  const frame = useRef<HTMLElement>(null);
  const focus = useKeptFocus(frame);
  const here = useRef<Place>({ selection });
  const returning = useRef<string>(undefined);
  // The previous row may only be drawn once the virtual list restores its
  // scroll position, or when the first page of traces has arrived.
  useLayoutEffect(() => {
    const id = returning.current;
    returning.current = undefined;
    // A line menu lives in a portal. Its opener disappears with the list,
    // so explicitly give the new trace the keyboard for Escape and Tab.
    if (!id && !traceId) return;
    const el = frame.current!, win = el.ownerDocument.defaultView!;
    el.focus({ preventScroll: true });
    if (!id) return;
    const observer = new win.MutationObserver(() => {
      if (el.ownerDocument.activeElement !== el) return observer.disconnect();
      find();
    });
    const find = () => {
      const target = [...el.querySelectorAll<HTMLElement>("[data-av-opener]")].find((x) => x.dataset["avOpener"] === id);
      if (!target && el.querySelector('[role="status"]')) return;
      observer.disconnect();
      target?.focus({ preventScroll: true });
      if (target && !target.closest(".av-d-list")) target.scrollIntoView({ block: "nearest" });
    };
    const handle = win.requestAnimationFrame(() => {
      if (el.ownerDocument.activeElement !== el) return;
      observer.observe(el, { childList: true, subtree: true });
      find();
    });
    return () => { win.cancelAnimationFrame(handle); observer.disconnect(); };
  }, [key, traceId]);
  const select = useRef({ onSelect, onWhole });
  select.current = { onSelect, onWhole };
  const show = useCallback((place: Place) => {
    own.current = keyOf(place.selection);
    brought.current = place.trace;
    setPicked(place.picked);
    if (place.selection?.type === "node" && place.tab) setTab(place.tab);
    if (place.selection?.type === "trace") setTraceTab("time");
    ask(place.span);
    select.current.onSelect(place.selection);
    if (!place.selection && place.tab && place.tab !== "overview") select.current.onWhole?.(place.tab);
  }, [ask]);
  const go = useCallback((place: Place) => {
    const active = frame.current?.ownerDocument.activeElement;
    const from = { ...here.current, opener: active?.getAttribute("data-av-opener") ?? place.opener };
    if (keyOf(place.selection) !== keyOf(from.selection)) setTrail((t) => [...t, from]);
    show(place);
  }, [show]);
  const back = () => {
    if (trace && traceTab === "time" && span && trace.spans.some((s) => s.id === span.id)) return ask();
    const place = trail.at(-1);
    if (!place) return onClose();
    returning.current = place.opener;
    setTrail(trail.slice(0, -1));
    show(place);
  };

  const given = useRef<ReadonlyMap<string, string>>(undefined);
  const hues = useMemo(() => (given.current = huesOf(app, given.current)), [app]);
  const hue = useCallback((id: string) => hues.get(id) ?? "var(--av-hue-0)", [hues]);
  const name = (id: string) => names.get(id) ??
    (pair?.edge.from === id ? pair.from : pair?.edge.to === id ? pair.to : undefined) ?? outsideHost.exec(id)?.[1] ?? "Removed";

  const highlighted = useRef(onHighlight);
  highlighted.current = onHighlight;
  const highlight = useCallback((path: Highlight | undefined) => highlighted.current?.(path), []);

  // A removed container's log stays with it until the reader leaves.
  const last = useRef<{ key: string; logs: readonly LogLine[] }>(undefined);
  if (!traceId && last.current?.key !== key) last.current = undefined;
  if (n && logs.length && last.current?.logs !== logs && logs.some((l) => l.node === n.id)) last.current = { key, logs };
  const available = halted ? [...new Set(logs.map((l) => l.node))]
    : app.nodes.filter((x) => actions.can?.(x.id, "logs")).map((x) => x.id);
  const frozen = !!n && (left !== undefined || !available.includes(n.id)) && !!last.current;
  const hasLog = !!n && (frozen || available.includes(n.id));
  const lines = traceLogs ?? (frozen ? last.current!.logs : logs);
  const tabs: Tab[] = selection ? ["overview"] : ["logs"];
  if (hasLog) tabs.push("logs");
  if ((!selection || n) && sources?.telemetry) tabs.push("traces");
  const what = selection ? tab : whole;
  const at = tabs.includes(what) ? what : tabs[0]!;
  const pick = (t: Tab) => selection ? setTab(t) : t !== "overview" && onWhole?.(t);
  const scope = logScope(available, n?.id, frozen ? undefined : picked);
  const wanted = halted || frozen ? ALONE : at === "logs" ? scope : n && at === "overview" && previewLog(n) ? [n.id] : ALONE;
  // Reading the trace of a log line must not interrupt its underlying stream.
  // Keep its paused position and multi-container selection when coming back.
  const requested = (!halted && traceId ? trail.at(-1)?.streams : undefined) ?? subscription(wanted, actions);
  here.current = { selection, tab: at, picked, span: span?.id, trace, streams: requested };
  const originPlace = traceId ? trail.at(-1) : here.current;
  const originEdge = originPlace?.selection?.type === "edge" ? edges.get(originPlace.selection.id) : undefined;
  const history = useHistory(traceQuery(originPlace, traceSettings, edge ?? originEdge), !!traceId);
  useEffect(() => {
    onLogs?.(JSON.parse(requested));
  }, [requested, onLogs]);
  useEffect(() => () => onLogs?.([]), [onLogs]);

  const data: Data = {
    app, forwards, logs: lines, loadingLogs, pollingLogs, logError, retryLogs, droppedLogs, now, halted,
    sources, edges, highlight, actions: halted ? NO_ACTIONS : actions, busy, nodes, hue, name, go, places,
    ...(traceId && { loadingLogs: retained.loading, logError: retained.error, retryLogs: retained.retry, droppedLogs: undefined }),
  };

  const cover = mode === "cover";
  let title: ReactNode, sub: ReactNode, glyph: ReactNode, badge: ReactNode, why: ReactNode, bar: ReactNode;
  if (n) {
    const state = stateOf(n), s = STATE[state], doing = Object.hasOwn(busy, n.id) && busy[n.id];
    const group = app.groups.find((g) => g.id === n.group);
    glyph = <NodeIcon n={n} size={18} />;
    title = <>
      <h2 className="truncate" title={n.name}>{n.name}</h2>
      <IconButton size="sm" tip="Copy name" icon={<Copy size={12} />} onClick={() => void copyText(n.name).then(() => notify("success", "Name copied to clipboard"))} />
    </>;
    sub = <>{whatIs(n)}{group?.kind === "instance" ? " in this instance" : group && <span className="av-d-in"> in {group.name}</span>}{n.kind === "external" && ", outside this instance"}</>;
    if (left !== undefined) {
      badge = <Badge tone="neutral"><Trash2 size={10} /> Removed</Badge>;
      why = <Why tone="neutral" mark={<Mark state="absent" />}>{n.name} was removed {lasting(left, now)} ago. Showing its last known state.</Why>;
    } else {
      badge = doing ? <Badge tone="info"><Spinner size={11} /> {doing}</Badge>
        : n.kind === "external" ? undefined : halted ? <Badge tone="neutral" title={`At ${clock(halted.at)}`}><Mark state={state} size={10} /> Was {s.word.toLowerCase()}</Badge>
        : <Badge tone={s.tone}><Mark state={state} size={10} /> {s.word}</Badge>;
      const reason = n.reason || n.cause;
      why = n.kind !== "external" && !doing && reason && n.status !== "running" && <Why tone={s.tone} mark={<Mark state={state} />}>{sentence(reason)}</Why>;
    }
    const controls = left === undefined && !halted && actionsFor(n, data);
    if (tabs.length > 1 || controls) bar = <>
      {tabs.length > 1 && <Tabs value={at} onChange={pick} tabs={tabs} />}
      <span className="spacer" />
      {controls}
    </>;
  } else if (edge) {
    const end = (id: string) => <button type="button" data-av-opener={id} className="truncate" disabled={!nodes.has(id)} title={name(id)}
      onClick={() => go({ selection: { type: "node", id }, tab: "overview" })}>{name(id)}</button>;
    title = <h2 className="av-d-ends">{end(edge.from)}<ArrowRight size={14} aria-label={edge.source === "declared" ? "depends on" : edge.source === "traces" ? "calls" : "connects to"} />{end(edge.to)}</h2>;
    sub = together.length > 1 && together.includes(edge) ? `${together.indexOf(edge) + 1} of ${together.length} connections`
      : edge.source === "traces" ? "Calls between two services"
      : edge.source === "sockets" ? isPast(edge, nodes) ? "A connection that was open" : "A connection between two services"
      : "Compose dependency";
    why = cut !== undefined && <Why tone="neutral" mark={<Mark state="absent" />}>Removed {lasting(cut, now)} ago. Showing its last known state.</Why>;
  } else if (trace) {
    title = <h2 className="truncate" title={trace.name}>{trace.name}</h2>;
    sub = <span className="av-d-facts"><b>{ms(trace.duration)}</b><span>{clock(trace.time)}</span><span>{count(touched(trace).length, "part")}</span><span>{count(trace.spans.length, "step")}</span>
      <button type="button" className="link muted mono" aria-label="Copy the trace id" data-tip="Copy the trace id" onClick={() => void copyText(trace.id).then(() => notify("success", "Trace id copied to clipboard"))}>{trace.id.slice(0, 8)}</button>
      {found.loading ? <span role="status">Refreshing trace…</span> : !kept && !found.error && <span data-tip="Newer traces took its place. It stays here until you close it.">no longer kept</span>}</span>;
    badge = trace.error ? <Badge tone="danger"><Failed size={10} /> Failed</Badge> : undefined;
    why = failure && <Why tone="danger" mark={<Failed />} action={<button type="button" className="link" onClick={() => (setTraceTab("time"), ask(failure.id))}>Show it</button>}>Failed in {name(failure.node)}{failure.peer && `, in its call to ${name(failure.peer)}`}: {failure.error}</Why>;
    const said = lines.length;
    bar = <>
      <Segmented<TraceTab> label="Trace details" value={traceTab} onChange={setTraceTab} options={[{ value: "time", label: "Timeline" }, { value: "logs", label: <>Logs{((!retained.loading && !retained.error) || said > 0) && <span className="av-d-count">{said}</span>}</> }]} />
      <span className="spacer" />
      {!cover && onHighlight && <IconButton size="sm" active={onMap} aria-pressed={onMap} icon={<Route size={14} />} tip={onMap ? "The map shows the way of this trace" : "Show the way of this trace on the map"} onClick={() => setOnMap(!onMap)} />}
    </>;
  } else if (traceId) {
    title = <h2 className="truncate">Trace {traceId.slice(0, 8)}</h2>;
  } else if (!selection) {
    title = cover && tabs.length > 1 && onWhole ? <Tabs value={at} onChange={pick} tabs={tabs} />
      : <h2 className="truncate">{at === "logs" ? "Logs of all containers" : "Traces of the application"}</h2>;
  }

  return (
    <DetailProvider value={data}>
      <aside ref={frame} {...focus} tabIndex={-1} className={cx("av-detail", `is-${mode}`, at === "logs" && "is-logs")} aria-label="Details" onKeyDown={(e) => {
        if (e.key !== "Escape" || e.defaultPrevented) return;
        e.preventDefault();
        e.stopPropagation();
        back();
      }}>
        <header className={cx("av-d-head", !selection && "is-whole", !!bar && "has-bar")}>
          {(trail.length > 0 || cover) && <IconButton size="sm" tip={trail.length ? "Back" : "Back to the map"} icon={<ArrowLeft size={15} />} onClick={back} />}
          {glyph && <span className={cx("av-d-glyph", n && `is-${stateOf(n)}`)}>{glyph}</span>}
          <div className="av-d-title">
            <div>{title ?? <h2>No longer there</h2>}</div>
            {sub && <p className="muted truncate">{sub}</p>}
          </div>
          {badge}
          {bar && <div className="av-d-bar-row">{bar}</div>}
          {!cover && <span className="av-d-window">
            {onExpand && <IconButton size="sm" tip={expanded ? "Show the map again" : "Use the whole panel"} icon={expanded ? <Minimize2 size={13} /> : <Maximize2 size={13} />} onClick={() => onExpand(!expanded)} />}
            <IconButton size="sm" tip="Close" icon={<X size={15} />} onClick={onClose} />
          </span>}
        </header>
        {why}
        <Boundary key={`${key} ${at}`} broken={(_, retry) => <Nothing title="Could not show details" actions={<Button size="sm" onClick={retry}>Try again</Button>}>The rest of the panel still works.</Nothing>}>
          {n && at === "overview" && <NodeView key={n.id} n={n} gone={left !== undefined} />}
          {at === "logs" && <Logs key={key} remember={`logs:${key}`} frozen={frozen} of={n?.id} shown={scope} available={available} onPick={setPicked} settings={logSettings} onSettings={setLogSettings} />}
          {at === "traces" && <Traces key={key} history={history} of={n?.id} settings={traceSettings} onSettings={setTraceSettings} remember={`traces:${key}:${traceSettings.show}`} />}
          {edge && <EdgeView key={edge.id} history={history} edge={edge} gone={cut !== undefined} among={together} onPick={(id) => show({ selection: { type: "edge", id } })} />}
          {trace && found.error && <ReadWarning retry={found.retry} busy={found.fetching}>Showing the last copy of this trace. {found.error}</ReadWarning>}
          {trace && <TraceView key={trace.id} trace={trace} tab={traceTab} onMap={onMap} picked={span?.id} asked={span?.asked ?? 0} onPick={ask} />}
          {traceId && !trace && (found.loading ? <div role="status" className="av-d-nothing"><Spinner />Loading trace…</div>
            : found.error ? <Nothing title="Could not load the trace" actions={<Button size="sm" onClick={found.retry}>Try again</Button>}>{found.error}</Nothing>
            : halted || sources?.telemetry === "off" ? <NoTraces />
            : <Nothing title="This trace is no longer kept" actions={<Button size="sm" onClick={back}>{trail.length ? "Back" : "Close"}</Button>}>
              Fleet keeps the newest traces in memory and drops the oldest first.
            </Nothing>)}
          {selection && !n && !edge && !traceId && (
            <Nothing title="No longer available" actions={<Button size="sm" onClick={onClose}>Close</Button>}>
              It was removed before it was opened here.
            </Nothing>
          )}
        </Boundary>
      </aside>
    </DetailProvider>
  );
}

const Tabs = ({ value, onChange, tabs }: { value: Tab; onChange: (t: Tab) => void; tabs: readonly Tab[] }) => <Segmented<Tab> label="Details" value={value} onChange={onChange} options={tabs.map((t) => ({ value: t, label: sentence(t) }))} />;

function Why({ tone, mark, action, children }: { tone: string; mark: ReactNode; action?: ReactNode; children: ReactNode }) {
  return <p className={`av-d-why is-${tone}`}>{mark}<span className="selectable grow">{children}</span>{action}</p>;
}

/** A non-running service can still have a real container to start. Use the
 * daemon's capabilities instead of guessing from the status or the image. */
function actionsFor(n: AppNode, data: Data) {
  const { actions: a, busy, app, name } = data;
  const doing = Object.hasOwn(busy, n.id) ? busy[n.id] : undefined;
  const offered = (["start", "stop", "restart", "shell", "setKind"] as const).filter((action) => a[action] && a.can?.(n.id, action));
  const group = app.groups.find((g) => g.id === n.group);
  const workload = group?.kind === "kubernetes";
  const noShell = workload && !!a.shell && !offered.includes("shell");
  if (!offered.length && !noShell) return null;
  const shellTip = noShell ? "No shell is available for this workload"
    : group?.kind === "instance" ? "Open a shell in this instance" : `Open a shell in ${n.name}`;
  const start = n.status === "absent" ? "Create and start" : n.status === "completed" ? "Run again" : "Start";
  const stop = async () => {
    const body = stopMessage(n, app.edges, name, workload);
    if (await confirm({ title: `Stop ${n.name}?`, body, confirm: "Stop", danger: true })) a.stop!(n.id);
  };
  return (
    <div className="av-d-acts">
      {offered.includes("start") && <Act icon={<Play size={13} />} label={start} disabled={!!doing} busy={doing === "Starting"} run={() => a.start!(n.id)} />}
      {offered.includes("restart") && <Act icon={<RotateCw size={13} />} label="Restart" tip={workload ? "Restart the pods with a rollout" : undefined} disabled={!!doing} busy={doing === "Restarting"} run={() => a.restart!(n.id)} />}
      {offered.includes("stop") && <Act icon={<Square size={12} />} label="Stop" tip={workload ? "Scale the workload to zero pods" : undefined} disabled={!!doing} busy={doing === "Stopping"} run={() => void stop()} />}
      {(offered.includes("shell") || noShell) && <Act icon={<SquareTerminal size={14} />} label="Shell" known tip={shellTip} disabled={!!doing || noShell} run={() => a.shell!(n.id)} />}
      {offered.includes("setKind") && <Act icon={<Shapes size={13} />} label="Change type" known tip="Choose the service type" menu disabled={!!doing} run={(el) => openMenu(el, kinds(n, data))} />}
    </div>
  );
}

function Act({ icon, label, tip, run, disabled, busy, menu, known }: { icon: ReactNode; label: string; tip?: string; run: (el: HTMLElement) => void; disabled?: boolean; busy?: boolean; menu?: boolean; /** Its picture says enough when room is short. */ known?: boolean }) {
  return <Button size="sm" variant="ghost" className={cx("av-d-act", known && "is-known")} icon={icon} aria-label={label} aria-haspopup={menu ? "menu" : undefined} tip={tip ?? label} disabled={disabled} busy={busy} onClick={(e) => run(e.currentTarget)}>{label}</Button>;
}

const CHOICES: [Kind, string[]][] = [
  ["service", []], ["web", []], ["worker", []], ["job", []], ["database", ["postgresql", "mysql", "mariadb", "mongodb"]], ["cache", ["redis", "valkey"]], ["queue", ["rabbitmq", "kafka", "nats"]], ["proxy", ["nginx", "traefik", "caddy"]],
  ["search", ["opensearch", "elasticsearch"]], ["storage", ["minio"]], ["identity", ["keycloak"]], ["observability", ["grafana", "prometheus", "jaeger"]], ["collector", ["opentelemetry"]], ["mail", ["mailpit"]], ["admin", []],
];

/** What the user can say a node is. */
function kinds(n: AppNode, { actions }: Data): MenuItem[] {
  const set = (kind: Kind, product?: string) => () => {
    actions.setKind!(n.id, kind, product);
  };
  const mine = !!n.corrected, product = n.product === "otel-collector" ? "opentelemetry" : n.product;
  return [
    { heading: "What is this?" },
    mine ? { label: "Use what Fleet detects", icon: <RotateCw size={13} />, run: () => actions.setKind!(n.id) } : { label: `${whatIs(n)}, detected`, checked: true, disabled: true },
    { separator: true },
    ...CHOICES.map(([kind, products]): MenuItem => {
      const label = sentence(KIND[kind]), on = n.kind === kind;
      if (!products.length) return { label, checked: mine && on, run: set(kind) };
      return { label, checked: mine && on, items: [...products.map((p) => ({ label: nameOf(p), checked: mine && on && product === p, run: set(kind, p) })), { separator: true }, { label: `Another ${KIND[kind]}`, checked: mine && on && !n.product, run: set(kind) }] };
    }),
  ];
}
