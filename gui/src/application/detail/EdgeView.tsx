// A line of the map: who calls whom, how fleet knows, how it goes.
import { ArrowRight, Cable, FileCode2, Waypoints } from "lucide-react";
import { useMemo } from "react";
import type { AppEdge } from "../model";
import { CallChart, MOST_MARKS } from "./CallChart";
import { useDetail } from "./context";
import { useHistory } from "../history";
import { Button, cx, Spinner } from "../shared/kit";
import { callsOn, type Call } from "./lib/spans";
import { Failed, Mark } from "../shared/marks";
import { clock, count, isFailing, isPast, isOff, ms, rate, share, STATE, stateOf } from "../shared/words";
import { moveFocus, Numbers, Section, useHeld } from "./parts";

export const SOURCE_ICON = { traces: Waypoints, sockets: Cable, declared: FileCode2 } as const;
const HOW = { traces: "Seen in traces", sockets: "Open connection, call rate unknown", declared: "Declared in Compose" };

/** Rows shown at once: the traces tab has the rest. */
const MOST = 60;

export function EdgeView({ edge, gone, among = [], onPick }: { edge: AppEdge; /** Not on the map any more. */ gone?: boolean; /** All that the clicked line stands for. */ among?: readonly AppEdge[]; onPick: (id: string) => void }) {
  const d = useDetail();
  const from = d.name(edge.from), to = d.name(edge.to);
  const history = useHistory(edge.source === "traces" ? { nodes: [edge.to] } : undefined);
  const traces = d.traces.length ? d.traces : history.traces;
  const known = useMemo(() => edge.source === "traces" ? callsOn(edge, traces) : [], [edge.source, edge.from, edge.to, traces]);
  const list = useHeld(known, `${edge.id}:${edge.source}`), calls = list.value.length ? list.value : known;
  const fresh = calls === known ? 0 : known.filter((c) => c.time > (calls[0]?.time ?? 0)).length;
  const open = (c: Call) => d.go({ selection: { type: "trace", id: c.trace.id }, span: c.span.id, trace: c.trace });
  const Icon = SOURCE_ICON[edge.source], past = gone || isPast(edge, d.nodes);
  const failed = calls.filter((c) => c.error).length;
  const target = d.nodes.get(edge.to);
  const group = d.app.groups.find((g) => g.id === d.nodes.get(edge.from)?.group);
  const off = [edge.from, edge.to].filter((id) => { const n = d.nodes.get(id); return n && n.kind !== "external" && isOff(stateOf(n)); }).map(d.name);
  return (
    <div className="av-d-body av-d-edge">
      <div className="av-d-col">
        {among.length > 1 && <Among edges={among} at={edge.id} onPick={onPick} />}
        <p className="av-d-how"><Icon size={15} aria-hidden /><span><b>{past && edge.source === "sockets" ? "Was connected" : HOW[edge.source]}.</b> {
          edge.source === "traces" ? `The traces of these services show ${from} calling ${to}.`
          : edge.source === "declared" ? gone ? `${from} depended on ${to}.` : `${group?.where ?? "The Compose file"} says that ${from} depends on ${to}.`
          : past ? `${from} had a connection to ${to}${off.length ? `. ${off.join(" and ")} ${off.length > 1 ? "do" : "does"} not run now, so it is closed` : ""}.`
          : edge.plumbing ? `${from} holds a connection to ${to}. By its port it carries telemetry.` : `${from} holds a network connection to ${to}.`
        }</span></p>
        {edge.source === "traces" ? (
          <Numbers of={[
            ["Calls", edge.rps === undefined ? "not known" : rate(edge.rps)],
            ["Failed", edge.errors === undefined ? "not known" : share(edge.errors), isFailing(edge) ? "danger" : undefined],
            ["Typical (p50)", edge.p50 === undefined ? "not known" : ms(edge.p50)],
            ["Slow (p95)", edge.p95 === undefined ? "not known" : ms(edge.p95)],
          ]} />
        ) : (!past || edge.source === "declared") && <Unknown edge={edge} from={from} to={to} />}
        {calls.length > 0 && (
          <Section title="How long each call took">
            <div {...list.props}><CallChart calls={calls} now={d.halted?.at ?? d.now} p50={edge.p50} p95={edge.p95} onOpen={open} /></div>
            <p className="muted av-d-hint">{calls.length > MOST_MARKS ? `${MOST_MARKS} of ${count(calls.length, "call")} are drawn: those that failed, the slowest and some of the rest.` : "Each mark is a call whose trace is kept here."} {d.sources?.sampled ? "Some calls were sampled." : "Percentiles are based on recent calls."}</p>
          </Section>
        )}
      </div>
      {edge.source === "traces" && (
        <Section className="av-d-col" title="Recent calls"
          note={!!calls.length && `${calls.length.toLocaleString("en-US")}${failed ? `, ${failed.toLocaleString("en-US")} failed` : ""}`}
          actions={fresh > 0 && <button type="button" className="link" onClick={list.renew}>{count(fresh, "new call")}</button>}>
          {history.error && <div role="alert" className="av-d-log-warning">
            <span className="grow selectable">{history.error}</span>
            <Button size="sm" busy={history.fetching} onClick={history.retry}>Try again</Button>
          </div>}
          {calls.length ? (
            <div className="av-d-calls" {...list.props} onKeyDown={(e) => moveFocus(e, ".av-d-call")}>
              {calls.slice(0, MOST).map((c) => (
                <button key={`${c.trace.id}${c.span.id}`} type="button" data-av-opener={`${c.trace.id}:${c.span.id}`} className={cx("av-d-call", c.error && "is-failed")} onClick={() => open(c)}>
                  <time className="muted">{clock(c.time)}</time>
                  <span className="truncate">{c.error ? <><Failed size={11} /> {c.error}</> : target?.kind === "database" || target?.kind === "cache" || target?.kind === "external" ? c.span.name : c.trace.name}</span>
                  <span className="av-d-call-ms">{ms(c.duration)}</span>
                </button>
              ))}
              {calls.length > MOST && <p className="muted">{count(calls.length - MOST, "older call")} not shown.</p>}
            </div>
          ) : history.loading ? <div className="muted" role="status"><Spinner /> Loading recent calls…</div>
            : history.error ? null : <p className="muted">{history.more
              ? "No matching call in the traces shown so far."
              : "Calls were counted, but no matching steps were found in the retained traces."}</p>}
          {history.more && calls.length < MOST && <div><Button size="sm" busy={history.fetching} onClick={history.more}>Load more</Button></div>}
        </Section>
      )}
    </div>
  );
}

/** The connections that run along one line of the map, the one that fails first. */
function Among({ edges, at, onPick }: { edges: readonly AppEdge[]; at: string; onPick: (id: string) => void }) {
  const d = useDetail();
  return (
    <Section title={`${edges.length} connections run along this line`}>
      <div className="av-d-among" onKeyDown={(e) => moveFocus(e, "button")}>
        {edges.map((e) => (
          <button key={e.id} type="button" className={cx(e.id === at && "is-on")} aria-current={e.id === at || undefined} onClick={() => onPick(e.id)}>
            <span className="truncate">{d.name(e.from)}</span><ArrowRight size={12} aria-label="to" /><span className="truncate">{d.name(e.to)}</span><span className="spacer" />
            {isFailing(e) && <span className="av-d-bad"><Failed size={10} /> {share(e.errors!)} fail</span>}
            <span className="muted">{e.source === "traces" ? (e.rps === undefined ? "" : rate(e.rps)) : e.source === "declared" ? "declared" : isPast(e, d.nodes) ? "was connected" : "open"}</span>
          </button>
        ))}
      </div>
    </Section>
  );
}

/** What nobody can tell about a line, and what would. */
function Unknown({ edge, from, to }: { edge: AppEdge; from: string; to: string }) {
  const { sources, actions, nodes, go, to: address } = useDetail();
  const muted = sources?.telemetry === "off", deaf = sources?.telemetry === "nothing-listening", collect = muted && actions.collectTelemetry;
  if (edge.source === "declared") {
    const services = [edge.from, edge.to].flatMap((id) => nodes.get(id) ?? []);
    return (
      <>
        <Section title="What this means">
          <p>Compose starts the dependency first. The dotted line shows this startup order even when a service is stopped.</p>
        </Section>
        {services.length > 0 && (
          <Section title="Services">
            <div className="av-d-among">
              {services.map((n) => (
                <button data-av-opener={`service-${n.id}`} key={n.id} type="button" onClick={() => go({ selection: { type: "node", id: n.id }, tab: "overview" })}>
                  <span className="truncate">{n.name}</span>
                  <span className="spacer" />
                  <Mark state={stateOf(n)} size={11} />
                  <span className="muted">{STATE[stateOf(n)].word}</span>
                </button>
              ))}
            </div>
          </Section>
        )}
      </>
    );
  }
  if (edge.plumbing) {
    return (
      <Section title="What this means">
        <p>It carries what fleet knows about other lines, not the calls of the application.</p>
        <p className="muted">Such lines are left out of the map unless you ask for them.</p>
      </Section>
    );
  }
  const silent = muted ? "Telemetry is off for this instance, so fleet sees only that the connection is open."
    : nodes.get(edge.from)?.telemetry ? `${from} sends telemetry, but there are no spans for this connection. Not every protocol is traced.`
    : deaf ? `No traces have arrived from ${from}. Apps here send telemetry to ${address ? `${address}, where` : "an address where"} nothing listens.`
    : sources?.telemetry === "encrypted" ? "Fleet cannot read encrypted telemetry on its way to the collector."
    : `No traces have arrived from ${from}. A connection alone shows only that it is open.`;
  return (
    <>
      <Section title="What is not known">
        <ul className="av-d-unknown"><li>how often {from} calls {to}</li><li>how long the answers take</li><li>whether calls fail</li></ul>
      </Section>
      <Section title="Why">
        <p>{silent}</p>
        {collect ? <div><Button size="sm" variant="primary" onClick={() => collect(true)}>Turn on telemetry</Button></div> : !deaf && !muted && sources?.telemetry !== "encrypted" && <p className="muted">With spans for these calls from {from}, this line would show how often they happen, how long they take and what failed.</p>}
      </Section>
    </>
  );
}
