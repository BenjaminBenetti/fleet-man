// The list of traces.
import { ArrowUp } from "lucide-react";
import { useMemo, useRef } from "react";
import type { HistoryQuery, useHistory } from "../history";
import type { AppEdge, Trace } from "../model";
import { useDetail, type Place } from "./context";
import { Button, cx, Segmented, Spinner } from "../shared/kit";
import { origin, spanTree, touched } from "./lib/spans";
import { bounds } from "./lib/stats";
import { Find } from "../shared/Find";
import { Failed } from "../shared/marks";
import { clock, count, lasting, ms } from "../shared/words";
import { moveFocus, Nothing, useHeld } from "./parts";
import { VirtualList, type ListHandle } from "./VirtualList";

export interface TraceSettings { show: "newest" | "slowest" | "errors"; query: string }
export const TRACE_SETTINGS: TraceSettings = { show: "newest", query: "" };

const keyOf = (t: Trace) => t.id;
const estimate = (_: Trace, width: number) => (width < 620 ? 52 : 34);

/** Keep the cursor when following a trace, so going back can restore a row
 * from an older page. The daemon searches the complete trace, including
 * routes and spans omitted from a list page. */
export function traceQuery(place: Place | undefined, settings: TraceSettings, edge?: AppEdge): HistoryQuery | undefined {
  if (edge?.source === "traces") return { kind: "calls", nodes: [edge.to] };
  if (place?.tab !== "traces") return;
  return {
    nodes: place.selection?.type === "node" ? [place.selection.id] : undefined,
    text: settings.query.trim() || undefined, errorsOnly: settings.show === "errors", slowest: settings.show === "slowest",
  };
}

export function Traces({ of, settings, onSettings, remember, history }: {
  of?: string; settings: TraceSettings; onSettings: (s: TraceSettings) => void; remember: string; history: ReturnType<typeof useHistory>;
}) {
  const d = useDetail();
  const n = of ? d.nodes.get(of) : undefined;
  const list = useRef<ListHandle>(null);
  const now = useMemo(() => {
    if (!d.traces.length) return history.traces;
    const q = settings.query.trim().toLowerCase();
    return d.traces.filter((t) => (!of || t.spans.some((s) => s.node === of || s.peer === of))
      && (settings.show !== "errors" || t.error)
      && (!q || [t.id, t.name, ...t.spans.flatMap((s) => [s.name, s.attributes["http.route"]])].some((s) => s?.toLowerCase().includes(q))))
      .sort(settings.show === "slowest" ? (a, b) => b.duration - a.duration : (a, b) => b.time - a.time);
  }, [d.traces, history.traces, of, settings]);
  const held = useHeld(now, JSON.stringify([settings, history.fetching, d.sources?.telemetry === "off"]));
  const here = held.value.length ? held.value : now;
  const fresh = useMemo(() => { if (here === now) return 0; const known = new Set(here.map((t) => t.id)); return now.filter((t) => !known.has(t.id)).length; }, [here, now]);
  const failed = here.filter((t) => t.error).length;
  const longest = useMemo(() => bounds(here.map((t) => t.duration), Infinity, 1).high, [here]);
  if (d.sources?.telemetry === "off" || (!here.length && !settings.query && settings.show === "newest" && !history.loading && !history.error)) {
    return <NoTraces what={n?.name} outside={n?.kind === "external"} />;
  }
  return (
    <div className="av-d-traces">
      <div className="av-d-tools">
        <Segmented value={settings.show} onChange={(show) => onSettings({ ...settings, show })} options={[
          { value: "newest", label: "Newest" }, { value: "slowest", label: "Slowest" },
          { value: "errors", label: <>Failed{failed > 0 && <span className="av-d-count">{failed}</span>}</>, tip: "Requests in which something failed" },
        ]} />
        <Find value={settings.query} onValue={(query) => onSettings({ ...settings, query })} label="Filter by name or id" />
        {!history.loading && !history.error && <span className="muted av-d-tally">{count(here.length, "trace")}{history.more && " shown"}</span>}
        {history.more && <Button size="sm" busy={history.fetching} onClick={history.more}>Load more</Button>}
      </div>
      {history.error && <div role="alert" className="av-d-log-warning">
        <span className="grow selectable">{history.error}</span>
        <Button size="sm" busy={history.fetching} onClick={history.retry}>Try again</Button>
      </div>}
      {here.length ? <div className="av-d-trace-body" {...held.props}>
        {fresh > 0 && <button type="button" className="av-d-fresh" onClick={() => (held.renew(), list.current?.show(0))}><ArrowUp size={12} aria-hidden /> {count(fresh, "new trace")}</button>}
        <VirtualList<Trace> key={remember} ref={list} label="Requests" remember={remember} className="av-d-trace-list" items={here} keyOf={keyOf} estimate={estimate} onKeyDown={(e) => moveFocus(e, ".av-d-trace")}>
          {(t) => <TraceRow t={t} longest={longest} />}
        </VirtualList>
      </div> : history.loading ? <div role="status" className="av-d-nothing"><Spinner />Loading traces…</div>
        : history.error ? null : settings.query ? (
          <Nothing title="No trace matches" actions={<Button size="sm" onClick={() => onSettings({ ...settings, query: "" })}>Clear the filter</Button>}>
            No {settings.show === "errors" && "failed "}trace here matches “{settings.query}”.
          </Nothing>
        ) : settings.show === "errors" ? <Nothing title="Nothing failed">No failed traces are kept here.</Nothing>
          : <NoTraces what={n?.name} outside={n?.kind === "external"} />}
    </div>
  );
}

function TraceRow({ t, longest }: { t: Trace; longest: number }) {
  const d = useDetail();
  const parts = touched(t).map(d.name);
  const why = t.error && !t.moreSpans ? origin(spanTree(t.spans)) : undefined;
  return (
    <button type="button" data-av-opener={t.id} className={cx("av-d-trace", t.error && "is-failed")} onClick={() => d.go({ selection: { type: "trace", id: t.id }, trace: t })}>
      <span className="av-d-trace-name"><b className="truncate">{t.name}</b></span>
      <span className="av-d-trace-what truncate" data-tip={parts.join(" → ")}>{why ? <><Failed size={11} /> {d.name(why.peer ?? why.node)}: {why.error}</> : <>{t.error && <><Failed size={11} /> Failed · </>}{parts.join(" → ")}{t.moreSpans && " …"}</>}</span>
      <span className="av-d-trace-bar"><i style={{ width: `${Math.max(0.5, (t.duration / longest) * 100)}%` }} /></span>
      <span className="av-d-trace-ms">{ms(t.duration)}</span>
      <time className="muted" data-tip={`${lasting(t.time, d.now)} ago`}>{clock(t.time)}</time>
    </button>
  );
}

/** Why there are no traces, and what would bring some. */
export function NoTraces({ what, outside }: { what?: string; outside?: boolean }) {
  const { sources, actions, halted } = useDetail();
  const to = sources?.unservedTarget;
  if (halted) return <Nothing title="Traces paused">{halted.why}</Nothing>;
  const telemetry = sources?.telemetry ?? "none-seen";
  if (telemetry === "off") return <Nothing title="Telemetry is off" actions={actions.collectTelemetry && <Button size="sm" variant="primary" onClick={() => actions.collectTelemetry!(true)}>Turn on telemetry</Button>}>You turned it off for this instance, so no new traces are kept.</Nothing>;
  if (sources?.standIn && (sources.waiting ?? telemetry !== "receiving")) return <Nothing title={what ? `No traces of ${what} yet` : "No traces yet"}>Fleet is listening at {sources.standIn}, where your apps send them. They appear here with the next requests.</Nothing>;
  if (telemetry === "nothing-listening") return <Nothing title={what ? `No traces have arrived from ${what}` : "No traces have arrived"}>Apps here send telemetry to {to ? `${to}, where` : "an address where"} nothing listens, and Fleet cannot listen there for them. Start a collector at that address to see traces here.</Nothing>;
  if (telemetry === "encrypted") return <Nothing title="No traces to read">Fleet cannot read encrypted telemetry. Check the traces in your collector.</Nothing>;
  if (telemetry === "receiving" && !what) return <Nothing title="No traces yet">Fleet is receiving telemetry. Traces will appear here when a service sends a request trace.</Nothing>;
  if (telemetry === "receiving") return <Nothing title={what ? `No traces of ${what}` : "No traces yet"}>{outside ? "No retained trace includes a call to this service." : "No retained trace includes this service. It may have had no requests yet, or it may lack OpenTelemetry instrumentation."}</Nothing>;
  return <Nothing title="No traces">None have arrived since Fleet began listening. Traces appear here once a service sends OpenTelemetry data to a collector in this instance.</Nothing>;
}
