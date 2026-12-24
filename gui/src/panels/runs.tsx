// The runs of a workflow: what each stage got, published and decided.
import type { IDockviewPanelProps } from "dockview-react";
import { Bell, Hand, MemoryStick, Play, RefreshCw, Rocket, RotateCcw, Square, SquareTerminal, Workflow } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { bridge, errorText, rpc } from "../api/client";
import type { Workflow as Definition, WorkflowRunSummary } from "../api/proto.gen";
import { openGroup } from "../actions/sessions";
import { select, useActiveKey } from "../store/ui";
import { ago, duration, refKey, type Tone } from "../lib/instance";
import { parseExact } from "../lib/json";
import * as wf from "../lib/workflow";
import { data, useData } from "../store/data";
import { notify, openDialog } from "../store/ui";
import { openQuestion, openRuns } from "../dock/open";
import { markRunRead, useUnread } from "../store/notifications";
import { Badge, Button, Callout, cx, Dot, Empty, Field, IconButton, Spinner, TextArea } from "../ui/basic";
import { confirm, Dialog, Loading } from "../ui/overlay";
import { AGENTLESS, WorkflowGraph, type StageState } from "./workflowGraph";

const TONE: Record<string, Tone> = { running: "info", succeeded: "success", needs_attention: "warning", failed: "danger", stopped: "neutral", cancelled: "neutral", pending: "neutral", creating: "info", recovering: "warning", waiting: "neutral" };

const time = (iso: string | undefined) => (iso ? Date.parse(iso) || 0 : 0);

/** The runs of a fleet's workflow, newest first; "" is all of them. */
async function listRuns(fleet: string, workflow: string): Promise<WorkflowRunSummary[]> {
  const of = async (f: string) => (await rpc("ListWorkflowRuns", { fleet: f, workflow })).runs.map((r) => ({ ...r, fleet: r.fleet || f }));
  let runs = await of(fleet);
  // An older daemon lists those of one fleet only.
  if (!fleet && runs.length === 0) runs = (await Promise.all(Object.keys(data().state?.fleets ?? {}).map(of))).flat();
  return runs.sort((a, b) => time(b.started) - time(a.started));
}

/** Keeps the runs current while they are on screen; a new `again` reads them at
 * once. */
function useRuns(fleet: string, workflow: string, visible: boolean, again: unknown): { runs: WorkflowRunSummary[] | undefined; problem: string; load: () => void } {
  const [runs, setRuns] = useState<WorkflowRunSummary[]>();
  const [problem, setProblem] = useState("");
  const load = () =>
    void listRuns(fleet, workflow).then(
      (r) => {
        setProblem("");
        setRuns(r);
      },
      (e: unknown) => setProblem(errorText(e)),
    );
  useEffect(() => {
    if (visible) load();
  }, [fleet, workflow, visible, again]);
  const busy = runs?.some((r) => r.status === "running");
  useEffect(() => {
    if (!visible) return;
    const t = setInterval(load, busy ? 4000 : 15000);
    return () => clearInterval(t);
  }, [visible, busy, fleet, workflow]);
  return { runs, problem, load };
}

export function useVisible(api: IDockviewPanelProps["api"]): boolean {
  const [visible, setVisible] = useState(api.isVisible);
  useEffect(() => {
    const d = api.onDidVisibilityChange((e) => setVisible(e.isVisible));
    return () => d.dispose();
  }, [api]);
  return visible;
}

/** The runs of every fleet's workflows. */
export function AllRuns({ visible }: { visible: boolean }) {
  const fleets = useData((s) => s.state?.fleets);
  // Agents that start and stop are a run's that went on.
  const { runs, problem } = useRuns("", "", visible, useData((s) => s.automation));
  const listed = fleets && runs?.filter((r) => fleets[r.fleet]).slice(0, 200);
  const unread = useUnreadByRun();
  return (
    <>
      {problem && <Callout tone="danger">{problem}</Callout>}
      {!listed && !problem && <Loading what="Loading…" />}
      {listed?.map((r) => {
        const running = r.status === "running";
        const held = running && !!r.waiting;
        const tone = held ? "warning" : (TONE[r.status] ?? "neutral");
        return (
          <div key={r.runId} className={cx("activity-row is-clickable", !!unread[r.runId] && "has-unread")} onClick={() => openRuns(r.fleet, r.workflow, r.runId)}>
            {running && !held ? <Spinner size={12} /> : <Dot tone={tone} />}
            <span className="grow truncate">{r.workflow} <span className="faint">{r.fleet}</span></span>
            {running && r.waitingForUser && <QuestionBadge />}
            <NotifiedBadge run={r} unread={unread[r.runId] ?? 0} />
            <span className={cx("truncate", tone === "danger" ? "tone-text-danger" : tone === "warning" ? "tone-text-warning" : "muted")} data-tip={r.failure || r.waiting || undefined} data-memory-wait={held || undefined}>{held ? "waiting for memory" : running ? r.stages?.join(", ") || "running" : r.failure || r.status.replace("_", " ")}</span>
            {(running || r.finished) && <span className="faint when-wide">{duration(r.started, r.finished || undefined)}</span>}
            <span className="faint" data-tip={new Date(r.started).toLocaleString()}>{ago(r.started)}</span>
          </div>
        );
      })}
      {listed?.length === 0 && <Empty icon={<Workflow size={20} />} title="No workflow runs yet">A run starts when a trigger fires, or by hand.</Empty>}
    </>
  );
}

/** The notifications not read yet, by run. */
function useUnreadByRun(): Record<string, number> {
  const unread = useUnread();
  return useMemo(() => {
    const out: Record<string, number> = {};
    for (const n of unread) out[n.runId] = (out[n.runId] ?? 0) + 1;
    return out;
  }, [unread]);
}

function QuestionBadge() {
  return <span className="badge tone-question" role="img" aria-label="Waiting for user" data-tip="Waiting for user"><Hand size={11} aria-hidden /> Question</span>;
}

/** A run held back by its workflow's memory limit. */
function MemoryBadge({ why, short }: { why: string; short?: boolean }) {
  return (
    <Badge tone="warning" className="memory-wait" title={why}>
      <MemoryStick size={11} /> {short ? "waiting" : "waiting for memory"}
    </Badge>
  );
}

function NotifiedBadge({ run, unread }: { run: WorkflowRunSummary; unread: number }) {
  const n = Math.max(run.notifications ?? 0, unread);
  if (!n) return null;
  return (
    <Badge tone={unread ? "warning" : "neutral"} className={cx("notified", unread > 0 && "is-unread")} title={unread ? `${unread} of its ${n === 1 ? "notification is" : `${n} notifications are`} not read` : `It notified ${n === 1 ? "once" : `${n} times`}`}>
      <Bell size={11} /> {n}
    </Badge>
  );
}

/** Asks for the input of a run and starts it. */
export function startRun(fleet: string, workflow: string, dirty = false, input = "{}"): void {
  openDialog((close) => <StartDialog fleet={fleet} workflow={workflow} dirty={dirty} input={input} onClose={close} />);
}

function StartDialog({ fleet, workflow, dirty, input, onClose }: { fleet: string; workflow: string; dirty: boolean; input: string; onClose: () => void }) {
  const [text, setText] = useState(input);
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const go = async () => {
    try {
      JSON.parse(text.trim() || "{}");
    } catch (e) {
      return setProblem(`Not JSON: ${errorText(e)}`);
    }
    setBusy(true);
    try {
      const { runId } = await bridge().call<{ runId: string }>("workflow.start", { fleet, workflow, input: text });
      onClose();
      openRuns(fleet, workflow, runId);
    } catch (e) {
      setProblem(errorText(e));
      setBusy(false);
    }
  };
  return (
    <Dialog title={`Run ${workflow}`} size="md" onClose={onClose} onSubmit={() => void go()} footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" icon={<Play size={14} />} busy={busy} onClick={() => void go()}>Run</Button></>}>
      {dirty && <Callout tone="warning">The editor has unsaved changes: this runs the saved definition.</Callout>}
      <Field label="Trigger payload" hint="JSON, handed to the stages that receive it" error={problem}><TextArea data-autofocus className="mono" rows={10} spellCheck={false} value={text} onValue={(v) => (setText(v), setProblem(""))} /></Field>
    </Dialog>
  );
}

export function RunsPanel({ params, api }: IDockviewPanelProps<{ fleet: string; workflow: string; run?: string; at?: number }>) {
  const { fleet, workflow } = params;
  const [picked, setPicked] = useState<string | undefined>(params.run);
  const visible = useVisible(api);
  const { runs, problem, load } = useRuns(fleet, workflow, visible, `${params.run}|${params.at}`);
  useEffect(() => {
    if (params.run) setPicked(params.run);
  }, [params.run, params.at]);
  // The run on screen stays there when a newer one starts.
  useEffect(() => {
    if (!picked && runs?.[0]) setPicked(runs[0].runId);
  }, [runs]);
  const id = picked ?? runs?.[0]?.runId;
  const unread = useUnreadByRun();
  return (
    <div className="runs">
      <aside className="runs-list">
        <header className="row">
          <b className="truncate">{workflow || "All workflows"}</b>
          <span className="spacer" />
          {workflow && <IconButton size="sm" tip="Run…" icon={<Play size={14} />} onClick={() => startRun(fleet, workflow)} />}
          <IconButton size="sm" tip="Refresh" icon={<RefreshCw size={14} />} onClick={load} />
        </header>
        {problem && <Callout tone="danger">{problem}</Callout>}
        {runs?.length === 0 && <p className="muted">No runs yet.</p>}
        {!runs && !problem && <Loading what="Loading…" />}
        {runs?.map((r) => (
          <button key={r.runId} type="button" className={cx("run-row", id === r.runId && "is-on", !!unread[r.runId] && "has-unread")} onClick={() => setPicked(r.runId)}>
            <span className="row">
              {r.status === "running" && r.waiting ? <MemoryBadge why={r.waiting} short /> : <Badge tone={TONE[r.status] ?? "neutral"}>{r.status.replace("_", " ")}</Badge>}
              {r.status === "running" && r.waitingForUser && <QuestionBadge />}
              <NotifiedBadge run={r} unread={unread[r.runId] ?? 0} />
              <span className="spacer" />
              <span className="faint">{ago(r.started)}</span>
            </span>
            {!workflow && <b className="truncate">{r.workflow}</b>}
            <span className="faint mono truncate">{r.runId}</span>
          </button>
        ))}
      </aside>
      <main className="run">{id ? <RunView key={id} fleet={fleet} id={id} visible={visible} onStatus={load} /> : runs && <Empty icon={<Play size={20} />} title="No runs yet." actions={workflow ? <Button icon={<Play size={14} />} onClick={() => startRun(fleet, workflow)}>Run…</Button> : undefined}>A run starts when a trigger fires, or by hand.</Empty>}</main>
    </div>
  );
}

function RunView({ fleet, id, visible, onStatus }: { fleet: string; id: string; visible: boolean; onStatus: () => void }) {
  const [run, setRun] = useState<wf.Run>();
  const [problem, setProblem] = useState("");
  const [stage, setStage] = useState<string>();
  const [stopping, setStopping] = useState(false);
  const last = useRef("");
  const load = () =>
    bridge().call<{ run: string }>("workflow.run", { fleet, runId: id }).then(
      ({ run }) => {
        const r = parseExact(run) as wf.Run;
        setProblem("");
        setRun(r);
        if (last.current && last.current !== r.status) onStatus();
        last.current = r.status;
      },
      (e: unknown) => setProblem(errorText(e)),
    );
  useEffect(() => void load(), [fleet, id]);
  const running = run?.status === "running";
  useEffect(() => {
    if (!visible || !running) return;
    const t = setInterval(() => void load(), 2500);
    return () => clearInterval(t);
  }, [visible, running]);
  const definition = useMemo(() => run && runWorkflowOf(run), [run && JSON.stringify(run.definition)]);
  const states = useMemo(() => {
    const out: Record<string, StageState> = {};
    if (!run) return out;
    for (const s of Object.keys(definition?.stages ?? {})) {
      const visit = wf.askingVisit(run, s);
      out[s] = { state: wf.stageState(run, s), rounds: run.visits?.filter((v) => v.stage === s).length ?? 0, asking: visit && { round: visit.round, questions: visit.questions } };
    }
    return out;
  }, [run, definition]);
  const decided = useMemo(() => (run ? wf.decided(run) : {}), [run]);
  // What is on screen is read.
  const said = run?.notifications?.length ?? 0;
  const unread = useUnread().some((n) => n.runId === id);
  useEffect(() => {
    if (visible && unread) markRunRead(id);
  }, [visible, unread, id]);
  if (problem && !run) return <Callout tone="danger">{problem}</Callout>;
  if (!run || !definition) return <Loading what="Loading…" />;
  const by = run.started_by;
  const visits = (run.visits ?? []).filter((v) => !stage || v.stage === stage);
  const stop = async () => {
    if (!(await confirm({ title: "Stop this run", body: "Its stages that have not finished are cancelled, their agents stop, and the run's instances are destroyed with any work in them that was not pushed.", confirm: "Stop", danger: true }))) return;
    setStopping(true);
    try {
      const { status } = await rpc("StopWorkflowRun", { fleet, runId: id }, { timeoutMs: 15_000 });
      if (status === "stopping") notify("info", "The run is stopping");
      await load();
    } catch (e) {
      notify("error", errorText(e));
    } finally {
      setStopping(false);
    }
  };
  const again = async () => {
    if (!(await confirm({ title: "Run again", body: "Starts a new run of the current definition with this run's payload.", confirm: "Run" }))) return;
    try {
      const { runId } = await bridge().call<{ runId: string }>("workflow.start", { fleet, workflow: run.workflow, input: run.trigger_payload === undefined ? "{}" : JSON.stringify(run.trigger_payload) });
      openRuns(fleet, run.workflow, runId);
      onStatus();
    } catch (e) {
      notify("error", errorText(e));
    }
  };
  return (
    <>
      <header className="run-head">
        {wf.memoryWait(run) ? <MemoryBadge why={wf.memoryWait(run)} /> : <Badge tone={TONE[run.status] ?? "neutral"}>{run.status.replace("_", " ")}</Badge>}
        {Object.values(states).some((s) => s.asking) && <QuestionBadge />}
        <span>round {run.round}</span>
        <span className="faint">{new Date(run.started).toLocaleString()} · {duration(run.started, run.finished)}</span>
        {run.trigger && <span className="faint truncate">by {run.trigger}</span>}
        {by && <span className="faint wrap-text" data-started-by>started by <button type="button" className="link" data-tip={`Open the run that started it: stage ${by.stage}${by.round > 1 ? `, round ${by.round}` : ""} of ${by.run_id}`} onClick={() => openRuns(fleet, by.workflow, by.run_id)}>{by.workflow}</button></span>}
        <span className="run-actions">
          {running && <Button size="sm" variant="ghost" icon={<Square size={13} />} busy={stopping} data-stop-run onClick={() => void stop()}>Stop</Button>}
          <Button size="sm" variant="ghost" icon={<RotateCcw size={13} />} onClick={() => void again()}>Run again</Button>
          <IconButton size="sm" tip="Refresh" icon={<RefreshCw size={14} />} onClick={() => void load()} />
        </span>
      </header>
      {problem && <Callout tone="warning">{problem}</Callout>}
      {run.failure && <Callout tone="danger">{run.failure}</Callout>}
      <div className="run-graph"><WorkflowGraph workflow={definition} states={states} decided={decided} selected={stage} onSelect={setStage} onAnswer={(stage, round, question) => void openQuestion(run.fleet, run.workflow, id, stage, round, question)} /></div>
      <div className="run-detail selectable">
        {said > 0 && <Notifications run={run} stage={stage} onStage={setStage} />}
        {running && Object.entries(run.pending_inputs ?? {}).map(([s, names]) => <p key={s} className="muted">{s} waiting for {[...names].sort().join(", ")}</p>)}
        {!stage && (run.skipped?.length ?? 0) > 0 && <p className="muted" data-skipped>Not taken this round: {[...run.skipped!].sort().join(", ")}</p>}
        {run.result !== undefined && !stage && <Json title="Result" value={run.result} open />}
        {!stage && run.trigger_payload !== undefined && <Json title="Trigger payload" value={run.trigger_payload} />}
        {!stage && run.prompt && <details><summary>Prompt</summary><pre className="code">{run.prompt}</pre></details>}
        {stage && <div className="row"><b>{stage}</b><Button size="sm" variant="ghost" onClick={() => setStage(undefined)}>Show every stage</Button></div>}
        {stage && visits.length === 0 && <p className="muted">{run.skipped?.includes(stage) ? "Not taken: a decision chose another case" : `Not reached${run.pending_inputs?.[stage] ? `: waits for ${run.pending_inputs[stage].join(", ")}` : ""}`}</p>}
        {visits.map((v) => <VisitCard key={`${v.stage}/${v.round}`} run={run} v={v} w={definition} />)}
      </div>
    </>
  );
}

const runWorkflowOf = wf.runWorkflow;

/** The run's notification history, including questions that were answered. */
function Notifications({ run, stage, onStage }: { run: wf.Run; stage?: string; onStage: (s: string) => void }) {
  const list = (run.notifications ?? []).filter((n) => !stage || n.stage === stage).reverse();
  if (!list.length) return null;
  return (
    <section className="run-notes" data-notifications>
      <h4><Bell size={13} /> {list.length === 1 ? "Notification" : `${list.length} notifications`}</h4>
      {list.map((n) => {
        const visit = wf.askingVisit(run, n.stage);
        const question = visit?.round === n.round && visit.questions?.find((q) => q.id === n.question_id);
        return (
          <div key={wf.notificationId(run.id, n)} className="run-note">
            <span className="faint" data-tip={new Date(n.at).toLocaleString()}>{new Date(n.at).toLocaleTimeString()}</span>
            <button type="button" className="link mono" onClick={() => onStage(n.stage)}>{n.stage}</button>
            {n.round > 1 && <span className="faint">round {n.round}</span>}
            <span className="grow wrap-text">{n.message}</span>
            {question && <Button size="sm" icon={<SquareTerminal size={13} />} onClick={() => void openQuestion(run.fleet, run.workflow, run.id, n.stage, n.round, question.id)}>Answer in terminal</Button>}
          </div>
        );
      })}
    </section>
  );
}

/** What a visit's choice led to, by the run's frozen definition. */
function ledTo(w: Definition, v: wf.Visit): string {
  const id = wf.decisionAfter(w, v.stage);
  const c = id && v.decision ? w.decisions[id]!.cases[v.decision] : undefined;
  return c ? ` → ${wf.caseText(w.decisions[id!]!, c)}` : "";
}

function VisitCard({ run, v, w }: { run: wf.Run; v: wf.Visit; w: Definition }) {
  const kind = wf.agentless(w.stages[v.stage]);
  if (kind) return <AgentlessVisit run={run} v={v} kind={kind} />;
  return <AgentVisit run={run} v={v} w={w} />;
}

/** The visit of a stage without an agent. Its result is what a notify stage
 * said, or the run a start stage started and, if it waited, how that ended. */
function AgentlessVisit({ run, v, kind }: { run: wf.Run; v: wf.Visit; kind: wf.Agentless }) {
  const { Icon, done } = AGENTLESS[kind];
  const said = kind === "notify" ? (v.output as { message?: string } | undefined)?.message : undefined;
  const started = kind === "start" ? wf.startedRun(run, v) : undefined;
  return (
    <section className="visit">
      <div className="row">
        <Badge tone={started?.status ? "neutral" : TONE[v.status] ?? "neutral"}>{v.status === "succeeded" ? (started?.status ? "ended" : done) : v.status === "running" ? "waiting" : v.status}</Badge>
        <b className="truncate">{v.stage}</b>
        <span className="faint">round {v.round} · <Icon size={11} /> {kind}</span>
        <span className="spacer" />
        {started && <Button size="sm" data-open-started icon={<Rocket size={13} />} onClick={() => openRuns(run.fleet, started.workflow, started.run_id)}>Open the run it started</Button>}
      </div>
      {started && <p className="faint row"><span className="truncate">{started.workflow}</span><span className="mono truncate">{started.run_id}</span>{started.status && <Badge tone={TONE[started.status] ?? "neutral"}>{started.status.replace("_", " ")}</Badge>}{v.decision && <Badge tone="accent">decided {v.decision}</Badge>}</p>}
      {started?.failure && <Callout tone="warning">{started.failure}</Callout>}
      {started?.result !== undefined && <Json title="What it returned" value={started.result} />}
      {v.error && <Callout tone="danger">{v.error}</Callout>}
      {v.waiting && <Callout tone="warning">{v.waiting}</Callout>}
      {said !== undefined && <p className="wrap-text">{said}</p>}
      {v.inputs && Object.keys(v.inputs).length > 0 && <Json title="Inputs" value={v.inputs} />}
    </section>
  );
}

function AgentVisit({ run, v, w }: { run: wf.Run; v: wf.Visit; w: Definition }) {
  const fleet = run.fleet;
  const asking = wf.askingVisit(run, v.stage) === v && v.questions?.[0];
  const there = data().state?.fleets[fleet]?.instances.some((i) => i.name === v.instance);
  const active = useActiveKey() === refKey({ fleet, instance: v.instance });
  const go = () => there && select({ kind: "instance", fleet, instance: v.instance });
  return (
    <section className={cx("visit", active && "is-active", !active && there && "is-clickable")} onClick={() => !active && go()}>
      <div className="row">
        <Badge tone={TONE[v.status] ?? "neutral"}>{v.status}</Badge>
        {asking && <QuestionBadge />}
        <b className="truncate">{v.stage}</b>
        <span className="faint">round {v.round} · {v.agent}</span>
        <span className="spacer" />
        <span className="faint">{duration(v.started, v.finished)}</span>
        {v.status === "running" && <Button size="sm" icon={<SquareTerminal size={13} />} onClick={(e) => {
          e.stopPropagation();
          if (asking) void openQuestion(fleet, run.workflow, run.id, v.stage, v.round, asking.id);
          else openGroup({ fleet, instance: v.instance }, wf.visitSession(v), true);
        }}>{asking ? "Answer in terminal" : "Terminal"}</Button>}
      </div>
      <p className="faint row">
        {there ? <button type="button" className="link mono truncate" onClick={go}>{v.instance}</button> : <span className="mono truncate">{v.instance}{v.released && " (gone)"}</span>}
        {v.session && <span className="mono faint truncate" data-tip="Its session in the instance the run's stages share">· {v.session}</span>}
        {v.decision && <Badge tone="accent">decided {v.decision}{ledTo(w, v)}</Badge>}
      </p>
      {v.error && <Callout tone="danger">{v.error}</Callout>}
      {v.waiting && <Callout tone="warning">{v.waiting}</Callout>}
      {v.inputs && Object.keys(v.inputs).length > 0 && <Json title="Inputs" value={v.inputs} />}
      {v.output !== undefined && <Json title="Output" value={v.output} open />}
    </section>
  );
}

function Json({ title, value, open }: { title: string; value: unknown; open?: boolean }) {
  return (
    <details open={open}>
      <summary>{title}</summary>
      <pre className="code">{JSON.stringify(value, null, 2)}</pre>
    </details>
  );
}
