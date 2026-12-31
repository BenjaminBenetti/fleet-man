import { Copy, FileCode2, Globe, Link2, X } from "lucide-react";
import { useMemo } from "react";
import type { AppEdge, AppNode } from "../model";
import { Button, confirm, copyText, cpuOf, IconButton, KeyValue, memoryOf, notify } from "../shared/kit";
import { NodeIcon } from "../shared/marks";
import { clock, hasPage, isOff, lasting, STATE, stateOf, whatIs } from "../shared/words";
import { useDetail } from "./context";
import { lastProblem } from "./lib/logs";
import { previewLog } from "./lib/scope";
import { Text } from "./Logs";
import { moveFocus, Numbers, Section } from "./parts";

export function NodeView({ n, gone }: { n: AppNode; gone: boolean }) {
  const d = useDetail();
  const into = d.app.edges.filter((e) => e.to === n.id && e.source === "declared");
  const out = d.app.edges.filter((e) => e.from === n.id && e.source === "declared");
  const group = d.app.groups.find((g) => g.id === n.group);
  const kubernetes = group?.kind === "kubernetes", process = group?.kind === "instance" || n.kind === "process";
  const up = !gone && !isOff(stateOf(n));
  const numbers = up && (n.cpu !== undefined || n.memory !== undefined);
  const ago = n.status === "completed" || n.status === "stopped";
  const dependencies = !gone && !!(into.length || out.length);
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
              n.cpu !== undefined && ["CPU", cpuOf(n.cpu)],
              n.memory !== undefined && ["Memory", memoryOf(n.memory)],
            ]} />
          )}
          {last && (
            <Section title={last.level === "error" ? "Last error in its log" : "Last warning in its log"} note={last.previous ? `Previous run · ${clock(last.time)}` : clock(last.time)}
              actions={<button type="button" className="link" onClick={() => d.go({ selection: { type: "node", id: n.id }, tab: "logs" })}>Open the log</button>}>
              <pre className="av-output selectable"><Text text={last.text} /></pre>
            </Section>
          )}
          {dependencies && <>
            <Dependencies title="Required by" edges={into} end="from" />
            <Dependencies title="Depends on" edges={out} end="to" />
          </>}
        </div>
      )}
      <Section className="av-d-col av-d-details" title="Details">
        <KeyValue rows={[
          !group && !n.corrected && ["Type", whatIs(n)],
          n.corrected && ["What it is", <span key="w">{whatIs(n)}<span className="muted">, set manually</span></span>],
          process && ["Where", "In this instance"],
          !!group && !process && [kubernetes ? "Namespace" : group.kind === "compose" ? "Project" : "Group", <span key="g">{group.name}{group.where && <span className="muted"> ({group.where})</span>}</span>],
          !!n.image && ["Image", <span key="i" className="mono">{n.image.split(/(?<=[/:@])/).map((part, i) => <span key={i}><wbr />{part}</span>)}</span>],
          !!n.ports?.length && [n.ports.length > 1 ? "Ports" : "Port", <Ports key="p" n={n} open={up && !d.halted} />],
          !!n.replicas && [kubernetes ? "Pods" : "Replicas", `${n.replicas.ready} of ${n.replicas.want} ready`],
          n.restarts !== undefined && ["Restarts", n.restarts === 0 ? "none" : String(n.restarts)],
          n.exitCode !== undefined && ["Exit code", String(n.exitCode)],
          !!n.since && !gone && [ago ? STATE[stateOf(n)].word : `${STATE[stateOf(n)].word} for`, <span key="s" data-tip={new Date(n.since).toLocaleString()}>{lasting(n.since, d.halted?.at ?? d.now)}{ago && " ago"}</span>],
        ]} />
        {process && <p className="muted av-d-hint">Stop or restart this process from the instance.</p>}
        {!gone && group?.canForget && d.actions.forget && (
          <div><Button size="sm" busy={Object.hasOwn(d.busy, group.id)} onClick={() => void forget()}>Forget project</Button></div>
        )}
      </Section>
    </div>
  );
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

function Dependencies({ title, edges, end }: { title: string; edges: AppEdge[]; end: "from" | "to" }) {
  const d = useDetail();
  if (!edges.length) return null;
  return (
    <Section title={title} className="av-d-lines">
      <div onKeyDown={(e) => moveFocus(e, ".av-d-line-row")}>
        {edges.map((e) => {
          const other = d.nodes.get(e[end]);
          return (
            <button key={e.id} type="button" className="av-d-line-row" onClick={() => d.go({ selection: { type: "edge", id: e.id } })}>
              <span className="av-d-line-name">
                <span className="av-d-dim">{other && <NodeIcon n={other} size={14} />}</span>
                <span className="truncate" title={d.name(e[end])}>{d.name(e[end])}</span>
              </span>
              <span className="av-d-line-note muted"><FileCode2 size={12} aria-hidden />Compose</span>
            </button>
          );
        })}
      </div>
    </Section>
  );
}
