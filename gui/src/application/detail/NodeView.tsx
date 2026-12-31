import { Copy, Globe, Link2, X } from "lucide-react";
import { useMemo, useRef } from "react";
import type { AppEdge, AppNode } from "../model";
import { Button, confirm, copyText, cpuOf, cx, IconButton, KeyValue, memoryOf, notify } from "../shared/kit";
import { useHistory } from "../history";
import { demand } from "../shared/demand";
import { cameIn } from "./lib/spans";
import { SOURCE_ICON } from "./EdgeView";
import { Failed, NodeIcon } from "../shared/marks";
import { captureLimit, clock, count, hasPage, isFailing, isOff, isPast, lasting, ms, rate, share, STATE, stateOf, whatIs } from "../shared/words";
import { useDetail } from "./context";
import { lastProblem } from "./lib/logs";
import { previewLog } from "./lib/scope";
import { Text } from "./Logs";
import { moveFocus, Numbers, Section } from "./parts";

export function NodeView({ n, gone }: { n: AppNode; gone: boolean }) {
  const d = useDetail();
  const into = d.app.edges.filter((e) => e.to === n.id && !e.plumbing);
  const out = d.app.edges.filter((e) => e.from === n.id && !e.plumbing);
  const ask = !gone && !into.length && n.kind !== "external" && n.kind !== "process" && d.sources?.telemetry === "receiving";
  const history = useHistory(ask ? { nodes: [n.id] } : undefined);
  const outside = useMemo(() => cameIn(n.id, history.traces), [n.id, history.traces]);
  const asked = gone ? undefined : demand(into);
  const group = d.app.groups.find((g) => g.id === n.group);
  const kubernetes = group?.kind === "kubernetes", process = group?.kind === "instance" || n.kind === "process";
  const up = !gone && n.kind !== "external" && !isOff(stateOf(n));
  const numbers = asked || (up && (n.cpu !== undefined || n.memory !== undefined));
  const ago = n.status === "completed" || n.status === "stopped";
  const observed = d.sources?.telemetry || [...into, ...out].some((e) => e.source !== "declared");
  const dependencies = !gone && !!(observed || into.length || out.length);
  const last = useMemo(() => previewLog(n) && lastProblem(d.logs, n.id), [d.logs, n]);
  const forget = async () => {
    if (!group?.canForget || !d.actions.forget) return;
    const yes = await confirm({
      title: `Forget ${group.name}?`,
      body: "Remove the remembered project from the map? Its Compose files stay in the workspace.",
      confirm: "Forget",
    });
    if (yes) d.actions.forget(group.id);
  };
  return (
    <div className="av-d-body av-d-node">
      {(numbers || last || dependencies) && (
        <div className="av-d-col">
          {numbers && (
            <Numbers of={[
              asked?.rps !== undefined && ["Calls to it", rate(asked.rps)],
              asked?.errors !== undefined && ["Failed", share(asked.errors), isFailing({ source: "traces", errors: asked.errors }) ? "danger" : undefined],
              up && n.cpu !== undefined && ["CPU", cpuOf(n.cpu)],
              up && n.memory !== undefined && ["Memory", memoryOf(n.memory)],
            ]} />
          )}
          {last && (
            <Section title={last.level === "error" ? "Last error in its log" : "Last warning in its log"} note={last.previous ? `Previous run · ${clock(last.time)}` : clock(last.time)}
              actions={<button type="button" className="link" onClick={() => d.go({ selection: { type: "node", id: n.id }, tab: "logs" })}>Open the log</button>}>
              <pre className="av-output selectable"><Text text={last.text} /></pre>
            </Section>
          )}
          {dependencies && <>
            <Calls title={observed ? "Called by" : "Required by"} edges={into} end="from"
              none={!observed || n.kind === "process" ? undefined
                : history.loading ? "Checking recent traces…"
                : history.error ? history.error
                : outside ? `${count(outside, "recent trace")} ${outside === 1 ? "begins" : "begin"} with a request to ${n.name} from outside the map.`
                : "No container on the map was seen calling it."} />
            <Calls title={observed ? "Calls" : "Depends on"} edges={out} end="to"
              none={!observed || into.length ? undefined : `${n.name} was not seen calling anything. Short connections can be missed.`} />
          </>}
        </div>
      )}
      <Section className="av-d-col av-d-details" title="Details">
        <KeyValue rows={[
          !group && !n.corrected && ["Type", whatIs(n)],
          n.corrected && ["What it is", <span key="w">{whatIs(n)}<span className="muted">, set manually</span></span>],
          n.kind === "external" && ["Where", "Outside this instance"],
          process && ["Where", "In this instance"],
          !!group && !process && [kubernetes ? "Namespace" : group.kind === "compose" ? "Project" : "Group", <span key="g">{group.name}{group.where && <span className="muted"> ({group.where})</span>}</span>],
          !!n.image && ["Image", <span key="i" className="mono">{n.image.split(/(?<=[/:@])/).map((part, i) => <span key={i}><wbr />{part}</span>)}</span>],
          !!n.ports?.length && [n.ports.length > 1 ? "Ports" : "Port", <Ports key="p" n={n} open={up && !d.halted} />],
          !!n.replicas && [kubernetes ? "Pods" : "Replicas", `${n.replicas.ready} of ${n.replicas.want} ready`],
          n.restarts !== undefined && ["Restarts", n.restarts === 0 ? "none" : String(n.restarts)],
          n.exitCode !== undefined && ["Exit code", String(n.exitCode)],
          up && !!d.sources?.telemetry && (!!n.telemetry || !n.product) && ["Telemetry", <Telemetry key="t" n={n} />],
          n.kind === "external" && !!n.reason && ["Address", <span key="a" className="mono">{n.reason.split(",")[0]}</span>],
          !!n.since && n.kind !== "external" && !gone && [ago ? STATE[stateOf(n)].word : `${STATE[stateOf(n)].word} for`, <span key="s" data-tip={new Date(n.since).toLocaleString()}>{lasting(n.since, d.halted?.at ?? d.now)}{ago && " ago"}</span>],
        ]} />
        {n.kind === "external" && <p className="muted av-d-hint">Fleet sees only its connections. It cannot tell how it is or restart it.</p>}
        {process && <p className="muted av-d-hint">Stop or restart this process from the instance.</p>}
        {!gone && group?.canForget && d.actions.forget && (
          <div><Button size="sm" busy={Object.hasOwn(d.busy, group.id)} onClick={() => void forget()}>Forget project</Button></div>
        )}
      </Section>
    </div>
  );
}

function Telemetry({ n }: { n: AppNode }) {
  const d = useDetail(), to = d.app.edges.find((e) => e.from === n.id && e.plumbing);
  if (d.sources?.telemetry === "off") return <span className="muted">off for this instance</span>;
  const limit = captureLimit(d.sources);
  if (limit) return <span className="muted">{limit}</span>;
  if (n.telemetry && !to && d.sources?.standIn) return <>sent to {d.sources.standIn}, taken in by Fleet</>;
  if (n.telemetry) return to ? <>sent to <button type="button" className="link" data-av-opener={to.to} onClick={() => d.go({ selection: { type: "node", id: to.to } })}>{d.name(to.to)}</button></> : <>received</>;
  if (d.sources?.telemetry === "encrypted") return <span className="muted">none readable, encrypted telemetry seen</span>;
  if (d.sources?.telemetry !== "nothing-listening") return <span className="muted">none seen</span>;
  const address = d.sources.unservedTarget;
  return <span className="muted">No traces have arrived. Apps here send telemetry to {address ? `${address}, where` : "an address where"} nothing listens.</span>;
}

/** Both kinds of address are on localhost inside the instance. */
function Ports({ n, open }: { n: AppNode; open: boolean }) {
  const { actions, forwards } = useDetail();
  return (
    <span className="av-d-ports">
      {n.ports!.map((p) => {
        const forward = forwards?.find((f) => f.node === n.id && f.port === p);
        const here = n.published?.includes(p) ? p : forward?.instancePort;
        const page = hasPage(n, p);
        const copy = () => void copyText(`localhost:${here}`).then(() => notify("success", "Instance address copied to clipboard"));
        return (
          <span key={p}>
            <span className="mono">{p}</span>
            {forward && (
              <span className="av-d-forward">
                {here ? <button type="button" className="link mono" data-tip="Copy the address in this instance" onClick={copy}>→ localhost:{here}</button>
                  : <Button size="sm" busy>Forwarding</Button>}
                {actions.closeForward && <IconButton size="sm" icon={<X size={13} />} tip={`Stop forwarding port ${p}`} onClick={() => actions.closeForward!(n.id, p)} />}
              </span>
            )}
            {here && open && page && actions.openPort && actions.can?.(n.id, "openPort", p) && (
              <Button size="sm" variant="soft" icon={<Globe size={12} />} onClick={() => actions.openPort!(n.id, p)}>Open in browser</Button>
            )}
            {here && open && !page && !forward && <IconButton size="sm" tip={`Copy localhost:${p}`} icon={<Copy size={12} />} onClick={copy} />}
            {!here && !forward && n.published && (open && actions.forwardPort && actions.can?.(n.id, "forwardPort", p)
              ? <Button size="sm" variant="soft" icon={<Link2 size={12} />} tip={`Forward to localhost in this instance${page ? " and open in browser" : ""}`} onClick={() => actions.forwardPort!(n.id, p)}>Forward</Button>
              : <span className="muted">internal</span>)}
          </span>
        );
      })}
    </span>
  );
}

const RANK = { traces: 0, sockets: 1, declared: 2 };
/** The busiest first, but not a new order with every breath of the numbers: a
 * row moves only when its rate has changed by more than a third. */
function useOrder(edges: readonly AppEdge[]): AppEdge[] {
  const rates = useRef(new Map<string, number>());
  const present = new Set(edges.map((e) => e.id));
  for (const id of rates.current.keys()) if (!present.has(id)) rates.current.delete(id);
  for (const e of edges) {
    const is = e.rps ?? 0, was = rates.current.get(e.id);
    if (was === undefined || Math.abs(is - was) > Math.max(is, was) / 3) rates.current.set(e.id, is);
  }
  return [...edges].sort((a, b) => RANK[a.source] - RANK[b.source] || rates.current.get(b.id)! - rates.current.get(a.id)!);
}

function Calls({ title, edges, end, none }: { title: string; edges: AppEdge[]; end: "from" | "to"; none?: string }) {
  const d = useDetail(), sorted = useOrder(edges);
  const measured = edges.some((e) => e.source === "traces");
  if (!edges.length) return none ? <Section title={title}><p className="muted">{none}</p></Section> : null;
  return (
    <Section title={title} className="av-d-lines">
      {measured && <div className="av-d-line-head muted">
        <span /><span data-tip="How often, on average">calls</span><span data-tip="The share of the calls that failed">failed</span>
        <span className="av-d-p50" data-tip="Half of the calls were this fast or faster">p50</span>
        <span data-tip="95 of 100 calls were this fast or faster">p95</span>
      </div>}
      <div onKeyDown={(e) => moveFocus(e, ".av-d-line-row")}>
        {sorted.map((e) => {
          const other = d.nodes.get(e[end]), Icon = SOURCE_ICON[e.source];
          return (
            <button key={e.id} type="button" className={cx("av-d-line-row", e.source !== "traces" && "is-note")} data-av-opener={e.id} onClick={() => d.go({ selection: { type: "edge", id: e.id } })}>
              <span className="av-d-line-name">
                <span className="av-d-dim">{other && <NodeIcon n={other} size={14} />}</span>
                <span className="truncate" title={d.name(e[end])}>{d.name(e[end])}</span>
              </span>
              {e.source === "traces" ? (
                <>
                  <span>{e.rps === undefined ? "" : rate(e.rps)}</span>
                  <span className={cx(isFailing(e) && "av-d-bad")}>{isFailing(e) && <Failed size={10} />}{e.errors === undefined ? "" : share(e.errors)}</span>
                  <span className="av-d-p50">{e.p50 === undefined ? "" : ms(e.p50)}</span>
                  <span>{e.p95 === undefined ? "" : ms(e.p95)}</span>
                </>
              ) : <span className="av-d-line-note muted"><Icon size={12} aria-hidden />{e.source === "declared" ? d.sources?.telemetry ? "declared, not seen" : "Compose" : isPast(e, d.nodes) ? "was connected" : "open, call rate unknown"}</span>}
            </button>
          );
        })}
      </div>
    </Section>
  );
}
