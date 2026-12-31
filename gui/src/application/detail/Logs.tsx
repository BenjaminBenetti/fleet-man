// The log of one container or several together.
import { ArrowDown, ChevronDown, Copy, Ellipsis, Plus, Unplug, WrapText, Waypoints, X } from "lucide-react";
import { memo, useCallback, useDeferredValue, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState } from "react";
import type { LogLine } from "../model";
import { useDetail } from "./context";
import { Button, copyText, cx, IconButton, notify, openMenu, Segmented, Spinner, Toggle, type MenuItem } from "../shared/kit";
import { filterLogs, rowsOf, searchParts, type Level } from "./lib/logs";
import type { Scope } from "./lib/scope";
import { HIDDEN } from "../shared/secrets";
import { Find } from "../shared/Find";
import { Mark } from "../shared/marks";
import { clock, count, isOff, lasting, stateOf } from "../shared/words";
import { Nothing, ReadWarning, Who } from "./parts";
import { VirtualList, type ListHandle } from "./VirtualList";

export interface LogSettings {
  level: Level;
  query: string;
  wrap: boolean;
}
export const LOG_SETTINGS: LogSettings = { level: "debug", query: "", wrap: true };

const ROW = 18, FEW = 12;
/** Longer lines are cut until they are asked for. */
const MOST = 8;
/** Cutting off less than this is not worth a click. */
const SPARE = 4;
const ids = new WeakMap<LogLine, number>();
let nextId = 0;
const idOf = (l: LogLine): number => ids.get(l) ?? (ids.set(l, ++nextId), nextId);

interface LogsProps {
  of?: string;
  traceId?: string;
  shown?: readonly string[];
  available?: readonly string[];
  onPick?: (ids?: Scope) => void;
  remember: string;
  frozen?: boolean;
  settings: LogSettings;
  onSettings: (s: LogSettings) => void;
}

export function Logs({ of, traceId, shown = [], available = [], onPick, remember, frozen, settings, onSettings }: LogsProps) {
  const d = useDetail();
  const list = useRef<ListHandle>(null);
  const before = d.places.logs.get(remember);
  const [follow, setFollow] = useState(before?.follow ?? !traceId);
  const [seen, setSeen] = useState(before?.seen ?? 0);
  useEffect(() => { d.places.logs.set(remember, { follow, seen }); }, [remember, follow, seen, d.places]);
  const newest = useRef(0);
  // Remember expansion across filtering and virtual scrolling without
  // keeping discarded lines and their text alive for the whole session.
  const [opened] = useState(() => new WeakSet<LogLine>());
  const [, resize] = useReducer((n: number) => n + 1, 0);
  const set = (change: Partial<LogSettings>) => onSettings({ ...settings, ...change });
  const query = useDeferredValue(settings.query);
  const scope = JSON.stringify(shown);
  const inScope = useMemo(() => {
    if (traceId) return d.logs.filter((l) => l.traceId === traceId);
    const selected = new Set<string>(JSON.parse(scope));
    return d.logs.filter((l) => selected.has(l.node));
  }, [d.logs, scope, traceId]);
  const lines = useMemo(() => filterLogs(inScope, { level: settings.level, query }), [inScope, settings.level, query]);
  const several = !!traceId || shown.length > 1;
  // In backoff the entire log can belong to a terminated run. Label it
  // once above the lines so that a stack trace keeps its indentation.
  const previousOnly = !several && inScope.length > 0 && inScope.every((l) => l.previous);
  const n = shown.length === 1 ? d.nodes.get(shown[0]!) : undefined;
  const live = !traceId && !d.halted && !frozen && shown.some((id) => {
    const node = d.nodes.get(id);
    return node && !isOff(stateOf(node));
  });
  const following = follow && live;
  newest.current = lines[lines.length - 1]?.time ?? 0;
  const changeFollow = useCallback((on: boolean) => {
    setFollow(on);
    if (!on) setSeen(newest.current);
  }, []);
  let fresh = 0;
  if (!following && live) while (fresh < lines.length && lines[lines.length - 1 - fresh]!.time > seen) fresh++;

  const open = useCallback((l: LogLine) => { opened.add(l); resize(); }, [opened]);
  // Show the line with its surroundings after the deferred query has cleared.
  const target = useRef<LogLine>(undefined);
  const around = (l: LogLine) => {
    target.current = l;
    changeFollow(false);
    set({ level: "debug", query: "" });
  };
  useLayoutEffect(() => {
    if (!target.current || query || settings.level !== "debug") return;
    list.current?.show(lines.indexOf(target.current));
    target.current = undefined;
  }, [lines, query, settings.level]);
  const toTrace = useCallback((l: LogLine) => {
    if (l.traceId) d.go({ selection: { type: "trace", id: l.traceId }, opener: `menu-${idOf(l)}` });
  }, [d.go]);
  const menu = (l: LogLine): MenuItem[] => [
    { label: "Copy line", icon: <Copy size={14} />, run: () => void copyText(l.text).then(() => notify("success", "Line copied to clipboard")) },
    { label: "Open its trace", icon: <Waypoints size={14} />, disabled: !l.traceId || !!traceId, tip: l.traceId ? undefined : "This line does not name a trace", run: () => toTrace(l) },
    { label: "Show the lines around it", disabled: !settings.query && settings.level === "debug", run: () => around(l) },
  ];
  // The rows are drawn once and kept: they reach the newest menu through this.
  const menus = useRef(menu);
  menus.current = menu;
  const openLine = useCallback((e: React.MouseEvent | HTMLElement, l: LogLine) => openMenu(e, menus.current(l)), []);
  const copy = () => void copyText(lines.map((l) => `${clock(l.time, true)} ${several ? `${d.name(l.node)} ` : ""}${l.previous ? "[previous run] " : ""}${l.text}`).join("\n")).then(() => notify("success", `${count(lines.length, "line")} copied to clipboard`));
  // The width of a character of the log's font, for the rows a line will take.
  const estimate = useCallback((l: LogLine, width: number) => {
    const { text } = l;
    if (!settings.wrap) return (rowsOf(text, Infinity) > MOST + SPARE ? MOST + 1 : rowsOf(text, Infinity)) * ROW + 4;
    // The same steps as in the style sheet.
    const stacked = width < (several ? 620 : 420);
    const beside = stacked ? 20 : (width < 620 ? 140 : 168) + (several ? 120 : 0) + (l.traceId && !traceId ? 30 : 0);
    const rows = rowsOf(l.previous && !previousOnly ? `Previous run ${text}` : text, Math.floor((width - beside) / 7.2));
    return ROW * (rows > MOST + SPARE ? MOST + 1 : rows) + 4 + (stacked ? ROW : 0) + (l.cut ? ROW : 0);
  }, [settings.wrap, several, previousOnly, traceId]);

  // The arrow keys go from line to line; Enter opens what can be done with one.
  const walk = (e: React.KeyboardEvent<HTMLElement>) => {
    const step = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0, box = e.currentTarget.getBoundingClientRect();
    if (!step || e.altKey || e.ctrlKey || e.metaKey) return;
    const all = [...e.currentTarget.querySelectorAll<HTMLElement>(".av-d-line-more")], at = all.findIndex((b) => b.closest(".av-d-line")!.contains(e.target as Node));
    const next = at >= 0 ? all[at + step] : all.filter((b) => b.getBoundingClientRect().bottom <= box.bottom).at(-1);
    e.preventDefault();
    next?.focus({ preventScroll: true });
    next?.closest(".av-d-line")!.scrollIntoView({ block: "nearest" });
  };

  const errors = inScope.filter((l) => l.level === "error").length;
  const warnings = errors + inScope.filter((l) => l.level === "warn").length;
  const filtered = lines.length !== inScope.length;
  return (
    <div className="av-d-logs">
      {(!traceId || inScope.length > FEW || filtered) && <div className="av-d-tools">
        {!of && !several && shown[0] && <Who id={shown[0]} />}
        {!traceId && onPick && available.length > 1 && !frozen && !d.halted && (
          <LogScope of={of} shown={shown} available={available} onPick={(ids) => { onPick(ids); setFollow(true); }} />
        )}
        {previousOnly && <span className="av-d-previous">Previous run</span>}
        <Segmented<Level> label="Log level" value={settings.level} onChange={(level) => set({ level })} options={[
          { value: "debug", label: "All", tip: "Every line" }, { value: "info", label: "Info", tip: "Info and worse" },
          { value: "warn", label: <>Warnings{warnings > 0 && <span className="av-d-count">{warnings}</span>}</>, tip: "Warnings and errors" },
          { value: "error", label: <>Errors{errors > 0 && <span className="av-d-count">{errors}</span>}</>, tip: "Errors only" },
        ]} />
        <div className="av-d-tools-end">
          <Find value={settings.query} onValue={(q) => set({ query: q })} label="Search the log" />
          <span className="muted av-d-tally">{filtered ? `${lines.length.toLocaleString("en-US")} of ${count(inScope.length, "line")}` : count(inScope.length, "line")}</span>
          {d.pollingLogs && live && <span className="muted">Recent lines, refreshed every few seconds</span>}
          <span className="spacer" />
          <IconButton size="sm" tip={settings.wrap ? "Keep each line on one row" : "Wrap long lines"} active={settings.wrap} aria-pressed={settings.wrap} icon={<WrapText size={14} />} onClick={() => set({ wrap: !settings.wrap })} />
          <IconButton size="sm" tip="Copy these lines" icon={<Copy size={14} />} disabled={!lines.length} onClick={copy} />
          {d.halted && !traceId && !frozen && <span className="av-d-halted" data-tip={`Nothing new since then: ${d.halted.why}`}><Unplug size={13} aria-hidden /><span>Stopped at {clock(d.halted.at)}<span className="av-d-halted-why">, {d.halted.why}</span></span></span>}
          {live && <label className="row muted av-d-follow">Follow <Toggle checked={following} onChange={(on) => (changeFollow(on), on && list.current?.toEnd())} label="Follow" /></label>}
        </div>
      </div>}
      {d.loadingLogs && !d.halted && !frozen && inScope.length > 0 && <p className="muted av-d-hint" role="status">Refreshing logs…</p>}
      {!traceId && !d.halted && !frozen && !!d.droppedLogs && (
        <p className="av-d-log-warning" role="status">{count(d.droppedLogs, "line")} skipped because logs arrived too quickly.</p>
      )}
      {!d.halted && !frozen && d.logError && (
        <ReadWarning retry={d.retryLogs} busy={d.loadingLogs}>{d.logError}</ReadWarning>
      )}
      {lines.length === 0 ? (
        filtered ? (
          <Nothing title="No line matches" actions={<Button size="sm" onClick={() => set({ query: "", level: "debug" })}>Show every line</Button>}>
            {settings.query ? <>None of the {count(inScope.length, "line")} here contains “{settings.query}”{settings.level !== "debug" && ` at the level ${settings.level === "warn" ? "warning" : settings.level} or worse`}.</> : `There are ${count(inScope.length, "line")} here, all less severe than this.`}
          </Nothing>
        ) : d.halted ? <Nothing title="Logs paused">{d.halted.why}</Nothing>
          : d.loadingLogs ? <div className="av-d-nothing" role="status"><Spinner />Loading logs…</div>
          : d.logError ? null
          : traceId ? <Nothing title="No line names this trace">Log lines are found by the trace id in them. Add the trace id to the log format of your services to see their lines here.</Nothing>
          : !shown.length ? <Nothing title="No logs available">No container here offers logs.</Nothing>
          : <Nothing title={live ? "No logs yet" : "No log lines"}>{several ? "These containers" : n?.name ?? "This container"} returned no lines.</Nothing>
      ) : (
        <div className="av-d-log-body">
          <VirtualList<LogLine> ref={list} label="Log lines" className={cx("av-d-log", !settings.wrap && "is-flat", several && "is-several")} items={lines} keyOf={idOf} estimate={estimate} follow={!traceId && follow} onFollow={traceId ? undefined : changeFollow} remember={remember} onKeyDown={walk}>
            {(l) => <Line l={l} who={several} markPrevious={!!l.previous && !previousOnly} query={query} open={opened.has(l)} onOpen={open} onTrace={l.traceId && !traceId ? toTrace : undefined} onMenu={openLine} />}
          </VirtualList>
          {live && !following && (
            <button type="button" className="av-d-paused" onClick={() => (setFollow(true), list.current?.toEnd())}>
              <ArrowDown size={13} /> {seen > 0 && fresh > 0 ? `${count(fresh, "new line")}, go to the newest` : "Paused, go to the newest"}
            </button>
          )}
        </div>
      )}
      {frozen && <p className="av-d-end muted">Showing previously loaded lines.</p>}
      {!traceId && !d.halted && !frozen && n && isOff(stateOf(n)) && lines.length > 0 && <p className="av-d-end muted"><Mark state={stateOf(n)} size={11} /> {n.status === "completed" ? "Finished" : "Stopped"}{n.since ? ` ${lasting(n.since, d.now)} ago` : ""}.</p>}
    </div>
  );
}

interface LineProps { l: LogLine; who: boolean; markPrevious: boolean; query: string; open: boolean; onOpen: (l: LogLine) => void; onTrace?: (l: LogLine) => void; onMenu: (e: React.MouseEvent | HTMLElement, l: LogLine) => void }

const Line = memo(function Line({ l, who, markPrevious, query, open, onOpen, onTrace, onMenu }: LineProps) {
  const { text } = l;
  const breaks = rowsOf(text, 160);
  const cut = !open && breaks > MOST + SPARE;
  return (
    <div className={cx("av-d-line", `is-${l.level}`)} onContextMenu={(e) => onMenu(e, l)}>
      <time data-tip={new Date(l.time).toLocaleString()}>{clock(l.time)}<span>.{String(new Date(l.time).getMilliseconds()).padStart(3, "0")}</span></time>
      <span className="av-d-level" role="img" aria-label={l.level}>{l.level === "error" ? <Mark state="failing" size={11} /> : l.level === "warn" ? <Mark state="unhealthy" size={11} /> : null}</span>
      {who && <Who id={l.node} />}
      <div className="av-d-line-text selectable">
        <span className={cx(cut && "is-cut")}>
          {markPrevious && <><span className="av-d-previous">Previous run</span>{" "}</>}
          <Text text={text} query={query} cut={cut} />
        </span>
        {cut && <button type="button" className="link" onClick={() => onOpen(l)}>Show all {text.includes("\n") ? count(text.split("\n").length, "row") : count(text.length, "character")}</button>}
        {!!l.cut && <span className="av-d-cut">The line goes on for {count(l.cut, "character")} that are not kept here.</span>}
      </div>
      {onTrace && <button type="button" className="av-d-line-trace" data-av-opener={idOf(l)} data-tip="Open the trace of this line" aria-label="Open the trace of this line" onClick={() => onTrace(l)}><Waypoints size={13} /></button>}
      <button type="button" data-av-opener={`menu-${idOf(l)}`} className="av-d-line-more" tabIndex={-1} data-tip="What can be done with this line" aria-label={`${clock(l.time)} ${l.previous ? "Previous run. " : ""}${text.slice(0, 200)}. More`} aria-haspopup="menu" onClick={(e) => onMenu(e.currentTarget, l)}><Ellipsis size={13} /></button>
    </div>
  );
});

/** A text with what the search found and what is hidden marked. */
export function Text({ text, query = "", cut }: { text: string; query?: string; cut?: boolean }) {
  const parts = searchParts(text, query), before = parts[0];
  // A stack can exceed the eight visible rows even with very few characters.
  // Keep a little context on the same line as the first match in a narrow log.
  if (cut && parts.length > 1 && before && !before.hit && rowsOf(before.text, 24) >= MOST) {
    const at = Math.max(before.text.lastIndexOf("\n") + 1, before.text.length - 60);
    before.text = `… ${before.text.slice(at)}`;
  }
  return parts.map((p, i) => {
    if (p.hit) return <mark key={i} className="av-d-hit">{p.text}</mark>;
    if (!p.text.includes(HIDDEN)) return p.text;
    return p.text.split(HIDDEN).flatMap((part, k) => (k ? [<span key={`${i}.${k}`} className="av-d-hidden" data-tip="Hidden: it looks like a secret">{HIDDEN}</span>, part] : [part]));
  });
}

/** Whose lines are shown, with a way to put more containers together. */
function LogScope({ of, shown, available, onPick }: Pick<LogsProps, "of"> & Required<Pick<LogsProps, "shown" | "available" | "onPick">>) {
  const d = useDetail();
  const readable = new Set(available);
  const can = d.app.nodes.filter((n) => readable.has(n.id));
  const groups = d.app.groups.map((g) => ({ g, nodes: can.filter((n) => n.group === g.id) })).filter((x) => x.nodes.length);
  const on = new Set(shown);
  const all = can.length > 1 && can.every((n) => on.has(n.id));
  // From all of them the first choice is the only one, the next ones are added.
  const toggle = (id: string) => onPick(all ? [id] : on.has(id) ? (shown.length > 1 ? shown.filter((x) => x !== id) : [...shown]) : [...shown, id]);
  const pick = (id: string, name: string): MenuItem => ({ label: name, checked: !all && on.has(id), run: () => toggle(id) });
  const items: MenuItem[] = [
    { label: "All containers", checked: all, run: () => onPick("all") },
    ...(of ? [{ label: `Only ${d.name(of)}`, checked: shown.length === 1 && on.has(of), run: () => onPick() }] : []),
    { separator: true },
    ...can.filter((n) => !groups.some(({ g }) => g.id === n.group)).map((n) => pick(n.id, n.name)),
    ...groups.map(({ g, nodes }): MenuItem => ({ label: g.name, checked: !all && nodes.every((n) => on.has(n.id)), items: [{ label: `All of ${g.name}`, checked: !all && nodes.every((n) => on.has(n.id)), run: () => onPick([...new Set([...(all ? [] : shown), ...nodes.map((n) => n.id)])]) }, { separator: true }, ...nodes.map((n) => pick(n.id, n.name))] })),
  ];
  const chips = all ? [] : shown.slice(0, shown.length > 3 ? 2 : 3);
  return (
    <span className="av-d-scope">
      {chips.map((id) => (
        <span key={id} className="av-d-chip"><Who id={id} />{shown.length > 1 && <button type="button" aria-label={`Leave out ${d.name(id)}`} data-tip={`Leave out ${d.name(id)}`} onClick={() => toggle(id)}><X size={11} /></button>}</span>
      ))}
      {!all && shown.length > chips.length && <span className="av-d-chip" data-tip={shown.map((id) => d.name(id)).join("\n")}>+{shown.length - chips.length}</span>}
      <button type="button" className={cx("av-d-chip", !all && "is-add")} data-tip={all ? "Show the lines of some containers only" : "Show the lines of other containers in between"} onClick={(e) => openMenu(e.currentTarget, items)}>{all ? <>All containers<ChevronDown size={12} /></> : <><Plus size={12} />Add</>}</button>
    </span>
  );
}
