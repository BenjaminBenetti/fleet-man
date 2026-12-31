// Details of a node, a declared dependency or the logs of the whole application.
import { ArrowLeft, ArrowRight, Copy, Maximize2, Minimize2, Play, RotateCw, Shapes, Square, SquareTerminal, Trash2, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { AppNode, Kind, LogLine, Selection } from "../model";
import { Badge, Boundary, Button, confirm, copyText, cx, IconButton, notify, openMenu, Segmented, Spinner, type MenuItem } from "../shared/kit";
import { Mark, NodeIcon } from "../shared/marks";
import { nameOf } from "../shared/products";
import { clock, KIND, lasting, sentence, short, STATE, stateOf, whatIs } from "../shared/words";
import { DetailProvider, huesOf, namesOf, type Detail as Data, type DetailActions, type DetailData, type Place, type Places, type Tab } from "./context";
import { EdgeView } from "./EdgeView";
import type { Mode } from "./lib/place";
import { logScope, previewLog, subscription, type Scope } from "./lib/scope";
import { Logs, LOG_SETTINGS } from "./Logs";
import { NodeView } from "./NodeView";
import { Nothing, useKeptFocus } from "./parts";

export interface DetailProps extends Omit<DetailData, "actions" | "busy" | "corrected" | "now"> {
  /** No selection opens the logs of all containers. */
  selection: Selection;
  onSelect: (s: Selection) => void;
  onClose: () => void;
  /** The dependencies that run along the clicked line. */
  among?: readonly string[];
  /** The log streams needed now. An empty list stops them. */
  onLogs?: (ids: readonly string[]) => void;
  actions?: DetailActions;
  busy?: Readonly<Record<string, string>>;
  corrected?: ReadonlySet<string>;
  now?: number;
  mode?: Mode;
  expanded?: boolean;
  onExpand?: (on: boolean) => void;
}

const NONE = new Set<string>(), IDLE = {}, NO_ACTIONS: DetailActions = {}, ALONE: readonly string[] = [];
const keyOf = (s: Selection) => (s ? `${s.type}:${s.id}` : "");

/** What was selected stays to be read if it disappears from the map. */
function useKept<T>(key: string, value: T | undefined, now: number): { value?: T; gone?: number } {
  const last = useRef<{ key: string; value: T; gone?: number }>(undefined);
  if (value !== undefined) last.current = { key, value };
  else if (last.current?.key === key) last.current.gone ??= now;
  else last.current = undefined;
  return last.current ?? {};
}

export function Detail({
  selection, onSelect, onClose, among = ALONE, actions = NO_ACTIONS, busy = IDLE, corrected = NONE,
  now = Date.now(), mode = "beside", expanded, onExpand, app, logs, halted, onLogs, loadingLogs, pollingLogs, logError, retryLogs, droppedLogs,
}: DetailProps) {
  const [tab, setTab] = useState<Tab>("overview");
  const [trail, setTrail] = useState<Place[]>([]);
  const [logSettings, setLogSettings] = useState(LOG_SETTINGS);
  const [picked, setPicked] = useState<Scope>();
  const [places] = useState<Places>(() => ({ rows: new Map(), logs: new Map() }));
  const key = keyOf(selection);
  const own = useRef(key);
  // A choice on the map starts a new trail. A multi-container log belongs
  // to the node which was selected at the time.
  const [subject, setSubject] = useState(key);
  if (subject !== key) {
    setSubject(key);
    setPicked(undefined);
    if (own.current !== key) setTrail([]);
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

  const frame = useRef<HTMLElement>(null);
  const focus = useKeptFocus(frame);
  const show = useCallback((place: Place) => {
    own.current = keyOf(place.selection);
    if (place.tab) setTab(place.tab);
    onSelect(place.selection);
  }, [onSelect]);
  const go = useCallback((place: Place) => {
    if (keyOf(place.selection) !== key) setTrail((t) => [...t, { selection, tab }]);
    show(place);
  }, [key, selection, tab, show]);
  const back = () => {
    const place = trail.at(-1);
    if (!place) return onClose();
    setTrail(trail.slice(0, -1));
    show(place);
  };

  const given = useRef<ReadonlyMap<string, string>>(undefined);
  const hues = useMemo(() => (given.current = huesOf(app, given.current)), [app]);
  const hue = useCallback((id: string) => hues.get(id) ?? "var(--av-hue-0)", [hues]);
  const name = (id: string) => names.get(id) ??
    (pair?.edge.from === id ? pair.from : pair?.edge.to === id ? pair.to : undefined) ?? "Removed";

  // A removed container's log stays with it until the reader leaves.
  const last = useRef<{ key: string; logs: readonly LogLine[] }>(undefined);
  if (last.current?.key !== key) last.current = undefined;
  if (n && logs.length && last.current?.logs !== logs && logs.some((l) => l.node === n.id)) last.current = { key, logs };
  const available = halted ? [...new Set(logs.map((l) => l.node))]
    : app.nodes.filter((x) => actions.can?.(x.id, "logs")).map((x) => x.id);
  const frozen = !!n && (left !== undefined || !available.includes(n.id)) && !!last.current;
  const hasLog = !!n && (frozen || available.includes(n.id));
  const lines = frozen ? last.current!.logs : logs;
  const at: Tab = !selection ? "logs" : hasLog ? tab : "overview";
  const scope = logScope(available, n?.id, frozen ? undefined : picked);
  const wanted = halted || frozen ? ALONE : at === "logs" ? scope : n && previewLog(n) ? [n.id] : ALONE;
  const requested = subscription(wanted, actions);
  useEffect(() => {
    onLogs?.(JSON.parse(requested));
  }, [requested, onLogs]);
  useEffect(() => () => onLogs?.([]), [onLogs]);

  const data: Data = {
    app, logs: lines, loadingLogs, pollingLogs, logError, retryLogs, droppedLogs, now, halted,
    actions: halted ? NO_ACTIONS : actions, busy, corrected, nodes, hue, name, go, places,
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
    sub = <>{whatIs(n)}{group?.kind === "instance" ? " in this instance" : group && <span className="av-d-in"> in {group.name}</span>}</>;
    if (left !== undefined) {
      badge = <Badge tone="neutral"><Trash2 size={10} /> Removed</Badge>;
      why = <Why tone="neutral" mark={<Mark state="absent" />}>{n.name} was removed {lasting(left, now)} ago. Showing its last known state.</Why>;
    } else {
      badge = doing ? <Badge tone="info"><Spinner size={11} /> {doing}</Badge>
        : halted ? <Badge tone="neutral" title={`At ${clock(halted.at)}`}><Mark state={state} size={10} /> Was {s.word.toLowerCase()}</Badge>
        : <Badge tone={s.tone}><Mark state={state} size={10} /> {s.word}</Badge>;
      const reason = n.reason || n.cause;
      why = !doing && reason && n.status !== "running" && <Why tone={s.tone} mark={<Mark state={state} />}>{sentence(reason)}</Why>;
    }
    const controls = left === undefined && !halted && actionsFor(n, data);
    if (hasLog || controls) bar = <>
      {hasLog && <Segmented<Tab> value={at} onChange={setTab} options={[{ value: "overview", label: "Overview" }, { value: "logs", label: "Logs" }]} />}
      <span className="spacer" />
      {controls}
    </>;
  } else if (edge) {
    const end = (id: string) => <button type="button" className="truncate" disabled={!nodes.has(id)} title={name(id)}
      onClick={() => go({ selection: { type: "node", id }, tab: "overview" })}>{name(id)}</button>;
    title = <h2 className="av-d-ends">{end(edge.from)}<ArrowRight size={14} aria-label="depends on" />{end(edge.to)}</h2>;
    sub = together.length > 1 && together.includes(edge) ? `${together.indexOf(edge) + 1} of ${together.length} dependencies` : "Compose dependency";
    why = cut !== undefined && <Why tone="neutral" mark={<Mark state="absent" />}>Removed {lasting(cut, now)} ago. Showing its last known state.</Why>;
  } else if (!selection) {
    title = <h2 className="truncate">Logs of all containers</h2>;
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
          {edge && <EdgeView key={edge.id} edge={edge} gone={cut !== undefined} among={together} onPick={(id) => show({ selection: { type: "edge", id } })} />}
          {selection && !n && !edge && (
            <Nothing title="No longer available" actions={<Button size="sm" onClick={onClose}>Close</Button>}>
              It was removed before it was opened here.
            </Nothing>
          )}
        </Boundary>
      </aside>
    </DetailProvider>
  );
}

function Why({ tone, mark, children }: { tone: string; mark: ReactNode; children: ReactNode }) {
  return <p className={`av-d-why is-${tone}`}>{mark}<span className="selectable grow">{children}</span></p>;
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
    const by = [...new Set(app.edges.filter((e) => e.to === n.id && e.source === "declared").map((e) => name(e.from)))];
    const body = workload ? "This will scale the workload to zero pods. Start restores the previous replica count."
      : by.length ? `${short(by)} ${by.length > 1 ? "depend" : "depends"} on ${n.name} in Compose.` : "This will stop the container.";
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
  ["search", ["opensearch", "elasticsearch"]], ["storage", ["minio"]], ["identity", ["keycloak"]], ["observability", ["grafana", "prometheus", "jaeger"]], ["mail", ["mailpit"]], ["admin", []],
];

/** What the user can say a node is. */
function kinds(n: AppNode, { actions, corrected }: Data): MenuItem[] {
  const set = (kind: Kind, product?: string) => () => {
    actions.setKind!(n.id, kind, product);
  };
  const mine = corrected.has(n.id);
  return [
    { heading: "What is this?" },
    mine ? { label: "Use what fleet detects", icon: <RotateCw size={13} />, run: () => actions.setKind!(n.id) } : { label: `${whatIs(n)}, detected`, checked: true, disabled: true },
    { separator: true },
    ...CHOICES.map(([kind, products]): MenuItem => {
      const label = sentence(KIND[kind]), on = n.kind === kind;
      if (!products.length) return { label, checked: mine && on, run: set(kind) };
      return { label, checked: mine && on, items: [...products.map((p) => ({ label: nameOf(p), checked: mine && on && n.product === p, run: set(kind, p) })), { separator: true }, { label: `Another ${KIND[kind]}`, checked: mine && on && !n.product, run: set(kind) }] };
    }),
  ];
}
