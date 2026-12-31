// One request: what it called, one after another, and where it took its time.
import { ChevronRight, Copy } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { CSSProperties } from "react";
import type { Span, Trace } from "../model";
import { useDetail } from "./context";
import { copyText, cx, IconButton, notify } from "../shared/kit";
import { Logs, LOG_SETTINGS, Text } from "./Logs";
import { HIDDEN } from "../shared/secrets";
import { origin, rowOf, seat, selfTime, spanTree, timeSpent, tracePath, waterfallRows, wayTo, type Row, type SpanNode } from "./lib/spans";
import { ticks } from "./lib/stats";
import { Failed } from "../shared/marks";
import { clock, count, ms, sentence, tick } from "../shared/words";
import { moveFocus, Section, Swatch } from "./parts";
import { VirtualList, type ListHandle } from "./VirtualList";

const keyOf = (r: Row) => r.key;

export type TraceTab = "time" | "logs";
export function TraceView({ trace, tab, onMap, picked, asked, onPick }: { trace: Trace; tab: TraceTab; /** The map shows the way of the request. */ onMap: boolean; picked?: string; /** Counts how often `picked` was asked for: each time it comes into view again. */ asked: number; onPick: (span: string | undefined) => void }) {
  const d = useDetail();
  const [settings, setSettings] = useState(LOG_SETTINGS);
  const roots = useMemo(() => spanTree(trace.spans), [trace]);
  const why = useMemo(() => origin(roots), [roots]);
  const spent = useMemo(() => timeSpent(roots), [roots]);
  const { highlight, app } = d;
  const chosen = trace.spans.find((s) => s.id === picked);
  const focus = chosen && seat(chosen);
  const path = useMemo(() => onMap ? tracePath(trace, app) : undefined, [onMap, trace, app]);
  useEffect(() => highlight(path && { ...path, focus }), [path, focus, highlight]);
  useEffect(() => () => highlight(undefined), [highlight]);
  return (
    <>
      <div className="av-d-sum"><Spent of={spent} wrong={why && seat(why)} /></div>
      {tab === "logs" ? <Logs traceId={trace.id} remember={`trace-log:${trace.id}`} settings={settings} onSettings={setSettings} /> : <Waterfall trace={trace} roots={roots} cause={why?.id} picked={picked} asked={asked} onPick={onPick} />}
    </>
  );
}

/** The parts of the application by the time they took themselves. */
function Spent({ of, wrong }: { of: { node: string; ms: number }[]; /** Where it failed. */ wrong?: string }) {
  const d = useDetail();
  const all = of.reduce((sum, s) => sum + s.ms, 0) || 1;
  const shown = of.slice(0, 5), rest = of.slice(5).reduce((sum, s) => sum + s.ms, 0);
  const said = (s: { node: string; ms: number }) => `${d.name(s.node)}: ${ms(s.ms)} by itself${s.node === wrong ? ". It failed here" : ""}`;
  return (
    <div className="av-d-spent" role="img" aria-label={`Time by part: ${shown.map((s) => `${d.name(s.node)} ${ms(s.ms)}${s.node === wrong ? ", failed" : ""}`).join(", ")}`}>
      <div className="av-d-spent-bar">{of.map((s) => <i key={s.node} className={cx(s.node === wrong && "is-failed")} style={{ flexGrow: s.ms / all, "--hue": d.hue(s.node) } as CSSProperties} data-tip={said(s)} />)}</div>
      <p>{shown.map((s) => <span key={s.node} className={cx(s.node === wrong && "is-failed")}>{s.node === wrong ? <Failed size={10} /> : <Swatch id={s.node} />}<span className="truncate">{d.name(s.node)}</span> <b>{ms(s.ms)}</b></span>)}{rest > 0 && <span className="muted">{of.length - 5} more <b>{ms(rest)}</b></span>}</p>
    </div>
  );
}

function Waterfall({ trace, roots, cause, picked, asked, onPick }: { trace: Trace; roots: SpanNode[]; cause?: string; picked?: string; asked: number; onPick: (id: string | undefined) => void }) {
  const [closed, setClosed] = useState<ReadonlySet<string>>(new Set());
  const [opened, setOpened] = useState<ReadonlySet<string>>(() => {
    const first = picked ?? cause;
    return new Set(first ? wayTo(roots, first).repeats : []);
  });
  const rows = useMemo(() => waterfallRows(roots, closed, opened), [roots, closed, opened]);
  const list = useRef<ListHandle>(null);
  const flip = (set: ReadonlySet<string>, key: string) => {
    const next = new Set(set);
    if (!next.delete(key)) next.add(key);
    return next;
  };
  const toggle = (r: Row) => (r.type === "repeat" ? setOpened(flip(opened, r.key)) : setClosed(flip(closed, r.key)));
  // A call chosen from elsewhere comes into view, whatever it is folded into. One
  // that failed opens where it failed.
  const [wanted, want] = useState<string | undefined>(picked ?? cause), first = useRef(true);
  useEffect(() => {
    if (first.current) return void (first.current = false);
    if (!picked) return;
    const way = wayTo(roots, picked);
    if (way.callers.some((c) => closed.has(c))) setClosed((c) => new Set([...c].filter((x) => !way.callers.includes(x))));
    if (way.repeats.some((r) => !opened.has(r))) setOpened((o) => new Set([...o, ...way.repeats]));
    want(picked);
  }, [picked, asked]);
  useEffect(() => {
    if (!wanted) return;
    const at = rowOf(rows, wanted);
    if (at < 0) return;
    list.current?.show(at);
    want(undefined);
  }, [wanted, rows]);
  const whole = Math.max(trace.duration, 0.01);
  const marks = ticks(whole, 4).filter((t) => t <= whole * 1.0001);
  const step = marks.length > 1 ? (marks[1]! / whole) * 100 : 100;
  const estimate = useCallback((r: Row, width: number) => (width < 620 ? 37 : 28) + (r.type === "span" && r.key === picked ? 220 : 0), [picked]);
  return (
    <div className="av-d-fall" style={{ "--step": `${step}%` } as CSSProperties}>
      <div className="av-d-axis" aria-hidden><span /><span className="av-d-ticks">{marks.map((t) => <i key={t} style={{ left: `${(t / whole) * 100}%` }} className={cx(t / whole > 0.93 && "is-last")}>{tick(t)}</i>)}</span><span /></div>
      <VirtualList<Row> ref={list} label="Steps of this trace" items={rows} keyOf={keyOf} estimate={estimate}
        onKeyDown={(e) => {
          if (moveFocus(e, ".av-d-span")) return;
          const row = rows[Number((e.target as HTMLElement).closest<HTMLElement>("[data-index]")?.dataset["index"])];
          if (!row || (e.key !== "ArrowRight" && e.key !== "ArrowLeft")) return;
          if (row.open !== (e.key === "ArrowRight")) toggle(row);
          e.preventDefault();
        }}>
        {(r) => (r.type === "repeat" ? <RepeatRow r={r} whole={whole} onToggle={() => toggle(r)} /> : (
          <>
            <SpanRow r={r} whole={whole} on={r.key === picked} cause={r.key === cause} onToggle={() => toggle(r)} onPick={() => onPick(r.key === picked ? undefined : r.key)} />
            {r.key === picked && <SpanDetail node={r.node} trace={trace} />}
          </>
        ))}
      </VirtualList>
    </div>
  );
}

/** How far in a name begins; the style sheet says how wide a step is. */
const indent = (depth: number) => ({ "--in": Math.min(depth, 12) }) as CSSProperties;
const part = (at: number, whole: number) => `${Math.max(0, Math.min(100, (at / whole) * 100))}%`;

function Caret({ open, what, onToggle }: { open: boolean; what: string; onToggle: () => void }) {
  return <span className={cx("av-d-caret", open && "is-open")} data-tip={open ? "Fold" : what} onClick={(e) => (e.stopPropagation(), onToggle())}><ChevronRight size={13} /></span>;
}

function SpanRow({ r, whole, on, cause, onToggle, onPick }: { r: Extract<Row, { type: "span" }>; whole: number; on: boolean; cause: boolean; onToggle: () => void; onPick: () => void }) {
  const d = useDetail();
  const s = r.node.span, who = seat(s);
  return (
    <button type="button" className={cx("av-d-span", on && "is-on", cause && "is-failed is-cause")} aria-expanded={on} onClick={onPick}>
      <span className="av-d-span-name" style={indent(r.depth)}>
        {r.node.children.length ? <Caret open={r.open} what={`Show ${count(r.node.children.length, "step")}`} onToggle={onToggle} /> : <span className="av-d-caret" />}
        <Swatch id={who} />
        <b title={d.name(who)}>{d.name(who)}</b>
        <span className="truncate" title={s.name}>{s.name}</span>
        {s.error && <span className={cx("av-d-fault", !cause && "is-passed")} data-tip={cause ? "It went wrong here" : "Failed because of a call it made"}><Failed size={11} /></span>}
      </span>
      <span className="av-d-span-track"><i className={cx("av-d-bar", s.error && (cause ? "is-failed" : "is-passed"))} style={{ left: part(s.start, whole), width: part(s.duration, whole), "--hue": d.hue(who) } as CSSProperties} /></span>
      <span className="av-d-span-ms">{ms(s.duration)}</span>
    </button>
  );
}

/** Many calls of one kind: each still has its own small bar. */
function RepeatRow({ r, whole, onToggle }: { r: Extract<Row, { type: "repeat" }>; whole: number; onToggle: () => void }) {
  const d = useDetail();
  const s = r.nodes[0]!.span, who = seat(s);
  return (
    <button type="button" className={cx("av-d-span is-repeat", r.errors > 0 && "is-failed")} aria-expanded={r.open} data-tip={r.open ? undefined : `Show the ${r.nodes.length} calls one by one`} onClick={onToggle}>
      <span className="av-d-span-name" style={indent(r.depth)}>
        <Caret open={r.open} what={`Show the ${r.nodes.length} calls`} onToggle={onToggle} />
        <Swatch id={who} />
        <b title={d.name(who)}>{d.name(who)}</b>
        <span className="av-d-times">{r.nodes.length} ×</span>
        <span className="truncate" title={s.name}>{s.name}</span>
        {r.errors > 0 && <span className="av-d-failed-n"><Failed size={11} /> {r.errors}</span>}
      </span>
      <span className="av-d-span-track">
        {r.nodes.slice(0, 400).map(({ span }) => <i key={span.id} className={cx("av-d-bar is-one", span.error && "is-failed")} style={{ left: part(span.start, whole), width: part(span.duration, whole), "--hue": d.hue(who) } as CSSProperties} />)}
      </span>
      <span className="av-d-span-ms" data-tip="All of them together">{ms(r.total)}</span>
    </button>
  );
}

const KIND: Record<Span["kind"], string> = { server: "answered a request", client: "made a call", producer: "sent a message", consumer: "handled a message", internal: "worked by itself" };

function SpanDetail({ node, trace }: { node: SpanNode; trace: Trace }) {
  const d = useDetail();
  const s = node.span, who = d.nodes.get(seat(s));
  const own = selfTime(node);
  const said = d.logs.filter((l) => l.traceId === trace.id && l.node === s.node && l.time >= trace.time + s.start - 1 && l.time <= trace.time + s.start + s.duration + 5).slice(0, 6);
  const names = Object.keys(s.attributes);
  return (
    <div className="av-d-span-detail">
      {s.error && <p className="av-d-why is-danger"><Failed /><span className="selectable">{sentence(s.error)}</span></p>}
      {node.orphan && <p className="av-d-why"><span>Fleet did not receive the parent step of this call.</span></p>}
      <p className="av-d-facts muted">
        <span><b>{d.name(s.node)}</b> {KIND[s.kind]}{s.peer && <> to <b>{d.name(s.peer)}</b></>}
          {s.caller && (!s.parent || node.orphan) && <> from <b>{d.name(s.caller)}</b></>}</span>
        <span>started after {ms(s.start)}</span>
        <span>took {ms(s.duration)}{node.children.length > 0 && own < s.duration * 0.98 && `, ${ms(own)} of it by itself`}</span>
        {who && <button type="button" data-av-opener={s.id} className="link" onClick={() => d.go({ selection: { type: "node", id: who.id }, tab: "overview" })}>Open {who.name}</button>}
      </p>
      {names.length > 0 && (
        <dl className="av-d-attributes">
          {names.map((k) => {
            const value = s.attributes[k]!;
            return (
              <div key={k}>
                <dt className="truncate" data-tip={k}>{k}</dt>
                <dd className="selectable"><Text text={value} /></dd>
                {value !== HIDDEN && <IconButton size="sm" tip={`Copy ${k}`} icon={<Copy size={11} />} onClick={() => void copyText(value).then(() => notify("success", `${k} copied to clipboard`))} />}
              </div>
            );
          })}
        </dl>
      )}
      {said.length > 0 && (
        <Section title={`What ${d.name(s.node)} logged meanwhile`}>
          <div className="av-d-said selectable">{said.map((l, i) => <p key={i} className={`is-${l.level}`}><time>{clock(l.time)}</time><span><Text text={l.text.slice(0, 600)} /></span></p>)}</div>
        </Section>
      )}
    </div>
  );
}
