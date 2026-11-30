// The workflow editor: stages are dropped on a canvas and connected by
// dragging, and the side panel edits what the selected one reads and decides.
import type { IDockviewPanelProps } from "dockview-react";
import { Bot, Code2, Crosshair, Flag, GitFork, History, LayoutGrid, Play, Plus, Redo2, Save, Trash2, Undo2, X, Zap } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent } from "react";
import { bridge, errorText } from "../api/client";
import type { Agent, MutationReply, Workflow } from "../api/proto.gen";
import { deleteItem } from "../actions/automation";
import { closeGuards } from "../dock/dock";
import { openAutomationItem, openRuns, openWorkflow } from "../dock/open";
import { withWarnings } from "../lib/instance";
import * as wf from "../lib/workflow";
import { useFleet } from "../store/data";
import { hasDialog, notify, setPrefs, ui, usePref } from "../store/ui";
import { Badge, Button, Callout, CommitInput, cx, Empty, Field, IconButton, Input, Select, TextArea } from "../ui/basic";
import { endDrag, startDrag } from "../ui/dnd";
import { confirm, Dialog, openMenu, prompt, type MenuItem } from "../ui/overlay";
import { openDialog } from "../store/ui";
import { startRun } from "./runs";
import { WorkflowGraph, type EdgeInfo, type XY } from "./workflowGraph";

const OUTCOME: Record<wf.Outcome, string> = { succeeded: "Succeeded", needs_attention: "Needs attention", failed: "Failed" };
const outcomes = wf.OUTCOMES.map((value) => ({ value, label: OUTCOME[value] }));
const outcomesAfter = (["needs_attention", "failed", "succeeded"] as const).map((value) => ({ value, label: OUTCOME[value] }));

/** Asking for a stage, answered by a click on the canvas. */
interface Picking {
  options: string[];
  what: string;
  done: (stage: string) => void;
}

export function WorkflowPanel({ params, api }: IDockviewPanelProps<{ fleet: string; name: string; draft?: string }>) {
  const f = useFleet(params.fleet);
  const stored = f?.settings?.workflows.find((w) => w.name === params.name);
  const agents = f?.settings?.agents ?? [];
  const [base, setBase] = useState<Workflow | undefined>(() => (stored ? wf.normalize(stored) : undefined));
  const [draft, setDraft] = useState<Workflow>(() => base ?? wf.emptyWorkflow());
  const [past, setPast] = useState<Workflow[]>([]);
  const [future, setFuture] = useState<Workflow[]>([]);
  const [chosen, setSelected] = useState<string | undefined>(base?.entryStage);
  // Undo and others' changes can take the chosen stage away.
  const selected = chosen && draft.stages[chosen] ? chosen : undefined;
  const [hint, setHint] = useState<{ text: string; bad?: boolean }>();
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const saving = useRef(false);
  const [pick, setPick] = useState<Picking>();
  const root = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(api.isVisible);
  const posKey = `${params.fleet}/${params.name || "@new"}`;
  const positions = usePref("workflowPositions")[posKey] ?? NONE;
  const dirty = base ? !wf.same(draft, base) : Object.keys(draft.stages).length > 0 || !!draft.name;
  const live = useRef({ draft, base, dirty });
  live.current = { draft, base, dirty };

  // The stored definition, while it was opened before the fleet was loaded,
  // or while nothing was changed here.
  const changedElsewhere = !!base && !!stored && !wf.same(wf.normalize(stored), base);
  const gone = !!base && !!f && !stored;
  useEffect(() => {
    if (!stored || (base && (!changedElsewhere || dirty))) return;
    const next = wf.normalize(stored);
    setBase(next);
    setDraft(next);
    setPast([]);
    setFuture([]);
    setPick(undefined);
    setSelected((s) => (s && next.stages[s] ? s : next.entryStage));
  }, [stored]);

  useEffect(() => {
    api.setTitle(`${dirty ? "• " : ""}${draft.name || params.name || params.draft || "New workflow"}`);
  }, [dirty, draft.name]);

  // Hidden panels stay mounted, and the graph would show through: its nodes
  // set their own visibility.
  useEffect(() => {
    const d = api.onDidVisibilityChange((e) => setVisible(e.isVisible));
    return () => d.dispose();
  }, [api]);

  useEffect(() => {
    const id = api.id;
    closeGuards.set(id, {
      dirty: () => live.current.dirty,
      ask: () => confirm({ title: "Discard unsaved changes?", body: `The workflow "${live.current.draft.name || "New workflow"}" has unsaved changes.`, confirm: "Discard", danger: true }),
    });
    return () => void closeGuards.delete(id);
  }, [api.id]);

  useEffect(() => {
    if (!dirty || !Object.keys(draft.stages).length) return setProblem("");
    const h = setTimeout(() => void bridge().call<{ error: string }>("workflow.validate", { fleet: params.fleet, item: { ...draft, name: draft.name || "new" } }).then((r) => setProblem(r.error), () => undefined), 200);
    return () => clearTimeout(h);
  }, [draft, dirty, agents]);

  if (!f) return <Empty title={`Fleet ${params.fleet} not found`} />;

  const apply: Apply = (edit, say) => {
    try {
      const now = live.current.draft;
      const next = edit(now);
      const done = typeof say === "function" ? say() : say;
      if (next === now || wf.same(next, now)) return done && setHint({ text: done }), true;
      setPast((p) => [...p.slice(-99), now]);
      setFuture([]);
      setDraft(next);
      live.current.draft = next;
      setHint(done ? { text: done } : undefined);
      return true;
    } catch (e) {
      setHint({ text: errorText(e), bad: true });
      return false;
    }
  };
  const undo = () => {
    const prev = past.at(-1);
    if (!prev) return;
    setFuture((x) => [draft, ...x]);
    setPast(past.slice(0, -1));
    setDraft({ ...prev, name: draft.name });
    setPick(undefined);
  };
  const redo = () => {
    const next = future[0];
    if (!next) return;
    setPast((x) => [...x, draft]);
    setFuture(future.slice(1));
    setDraft({ ...next, name: draft.name });
    setPick(undefined);
  };
  const move = (p: Record<string, XY>) => setPrefs({ workflowPositions: { ...ui().prefs.workflowPositions, [posKey]: { ...ui().prefs.workflowPositions[posKey], ...p } } });

  const addStage = (agent: string, at?: XY, from?: string) => {
    const id = wf.suggestedStageId(live.current.draft, agent);
    const ok = apply((w) => {
      const n = wf.addStage(w, id, agent);
      return from ? wf.connect(n, from, id).workflow : n;
    }, from ? `${id} reads the result of ${from}` : `Added ${id}`);
    if (!ok) return;
    if (at) move({ [id]: at });
    setSelected(id);
  };
  const askStage = (e: MouseEvent | HTMLElement, at?: XY, from?: string) => {
    if (!agents.length) return setHint({ text: "No available choices for Agent definition: add an agent first", bad: true });
    openMenu(e, [{ heading: "Stage run by" }, ...agents.map((a) => ({ label: a.name, icon: <Bot size={14} />, run: () => addStage(a.name, at, from) }))]);
  };
  const deleteStage = async (id: string) => {
    if (await confirm({ title: "Remove stage and its connections?", body: `Remove stage "${id}" from the draft?`, confirm: "Remove", danger: true })) {
      apply((w) => wf.removeStage(w, id));
      setSelected(wf.stageOrder(live.current.draft)[0]);
    }
  };
  const connectTo = (from: string, to: string, loop: boolean) => {
    // It may be the answer to a question asked a few edits ago.
    const draft = live.current.draft;
    if (!from) {
      const s = draft.stages[to]!;
      if (Object.values(s.inputs).includes(wf.PAYLOAD)) return setHint({ text: `${to} already receives the trigger payload` });
      const name = wf.inputNameFor(s, "event");
      if (apply((w) => wf.bind(w, to, name, wf.PAYLOAD), `${to} receives the trigger payload as "${name}"`)) setSelected(to);
      return;
    }
    if (wf.returnTargets(draft, from).includes(to)) return setSelected(from), askLoop(from, to);
    if (loop) return setHint({ text: "A decision loops back to a stage before it", bad: true });
    try {
      const r = wf.connect(draft, from, to);
      apply(() => r.workflow, r.already ? `Already connected. ${to} reads this result as "${r.name}".` : `${to} reads this result as "${r.name}". Rename the input beside the graph.`);
      setSelected(to);
    } catch (e) {
      setHint({ text: errorText(e), bad: true });
    }
  };
  const askLoop = (from: string, to: string) => openDialog((close) => <LoopDialog w={draft} from={from} to={to} onApply={(edit) => apply(edit)} onClose={close} />);

  const save = async () => {
    if (saving.current) return;
    let name = draft.name.trim();
    if (!name) {
      name = (await prompt({ title: "Save workflow", label: "Workflow name", hint: "It cannot be renamed later: triggers name it", maxLength: 1024, submit: "Save" })) ?? "";
      if (!name) return;
    }
    const sent = live.current.draft;
    const item = { ...sent, name };
    saving.current = true;
    setBusy(true);
    try {
      const r = await bridge().call<Partial<MutationReply> | null>("workflow.save", { fleet: params.fleet, item, base: base ?? null });
      notify(r?.warnings?.length ? "warning" : "success", withWarnings(`Saved ${name}`, r?.warnings));
      setHint(undefined);
      if (base) {
        const kept = r?.state?.fleets[params.fleet]?.settings?.workflows.find((w) => w.name === name);
        const next = kept ? wf.normalize(kept) : item;
        setBase(next);
        if (live.current.draft === sent) setDraft(next);
        return;
      }
      live.current.dirty = false;
      const all = ui().prefs.workflowPositions;
      setPrefs({ workflowPositions: { ...all, [`${params.fleet}/${name}`]: all[posKey] ?? {}, [posKey]: {} } });
      openWorkflow(params.fleet, name);
      api.close();
    } catch (e) {
      setHint({ text: errorText(e), bad: true });
    } finally {
      saving.current = false;
      setBusy(false);
    }
  };
  // A new workflow's panel gives way to the stored one's when it is saved.
  const frozen = busy && !base;
  const reload = () => {
    if (!stored) return;
    const next = wf.normalize(stored);
    setPast((p) => [...p, draft]);
    setBase(next);
    setDraft(next);
    setPick(undefined);
  };

  const stageMenu = (e: MouseEvent, id: string) => {
    setSelected(id);
    const s = draft.stages[id]!;
    const loops = wf.returnTargets(draft, id);
    const forward = wf.connectable(draft, id);
    const items: MenuItem[] = [
      { label: "Send its result to", icon: <Zap size={14} />, disabled: !forward.length, items: forward.map((t) => ({ label: t, run: () => connectTo(id, t, false) })) },
      { label: "Receive the trigger payload", disabled: Object.values(s.inputs).includes(wf.PAYLOAD), run: () => connectTo("", id, false) },
      { label: "Receive a previous round's result of", items: wf.stageOrder(draft).map((t) => ({ label: t, run: () => apply((w) => wf.bind(w, id, wf.inputNameFor(w.stages[id]!, t), wf.previousRef(t))) })) },
      { label: "Loop back to", icon: <GitFork size={14} />, disabled: !loops.length, items: loops.map((t) => ({ label: t, run: () => askLoop(id, t) })) },
      { label: "Finish on a value…", icon: <Flag size={14} />, run: () => openDialog((close) => <FinishDialog w={draft} stage={id} onApply={(edit) => apply(edit)} onClose={close} />) },
      { separator: true },
      { label: "Run by", icon: <Bot size={14} />, items: agents.map((a) => ({ label: a.name, checked: a.name === s.agent, run: () => apply((w) => wf.setAgent(w, id, a.name)) })) },
      { label: "Make entry stage", disabled: draft.entryStage === id, run: () => apply((w) => wf.setEntry(w, id)) },
      { separator: true },
      { label: "Remove stage…", icon: <Trash2 size={14} />, hint: "d", danger: true, run: () => void deleteStage(id) },
    ];
    openMenu(e, items);
  };
  const edgeMenu = (e: MouseEvent, info: EdgeInfo) => {
    setSelected(info.stage);
    openMenu(e, info.names.flatMap((n): MenuItem[] => [
      ...(info.kind === "route" ? [] : [{ label: `Rename "${n}"…`, run: () => void renameInput(info.stage, n) }]),
      { label: `Remove "${n}"`, icon: <X size={14} />, danger: true, run: () => apply((w) => (info.kind === "route" ? wf.removeRoute(w, info.stage, n) : wf.removeInput(w, info.stage, n))) },
    ]));
  };
  const renameInput = async (stage: string, name: string) => {
    const to = await prompt({ title: `Rename an input of ${stage}`, label: "Read this result as", hint: "This is the key the receiving agent reads in its input JSON.", value: name, maxLength: 1024, submit: "Rename" });
    if (to) apply((w) => wf.renameInput(w, stage, name, to));
  };

  const keys = (e: KeyboardEvent) => {
    const t = e.target as HTMLElement;
    if (hasDialog() || frozen) return;
    const mod = e.ctrlKey || e.metaKey;
    if (mod && e.key === "s") {
      e.preventDefault();
      e.stopPropagation();
      t.blur();
      setTimeout(() => void save());
      return;
    }
    if (/^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)) return;
    if (mod && e.key.toLowerCase() === "z") {
      e.preventDefault();
      return e.shiftKey ? redo() : undo();
    }
    if (mod || e.altKey) return;
    const order = wf.stageOrder(draft);
    const at = selected ? order.indexOf(selected) : -1;
    const step = (d: number) => order.length && setSelected(order[Math.max(0, Math.min(order.length - 1, at + d))]);
    const run: Record<string, () => void> = {
      ArrowDown: () => step(1), j: () => step(1), Tab: () => step(1), ArrowUp: () => step(-1), k: () => step(-1),
      a: () => askStage(root.current!.querySelector<HTMLElement>("[data-add]")!),
      s: () => void save(), H: () => base && openRuns(f.name, base.name),
      c: () => selected && setPick({ options: wf.connectable(draft, selected), what: `Send ${selected}'s result to…`, done: (to) => connectTo(selected, to, false) }),
      b: () => selected && setPick({ options: order, what: `Send a previous result back to ${selected} from…`, done: (src) => apply((w) => wf.bind(w, selected, wf.inputNameFor(wf.stageOf(w, selected), src), wf.previousRef(src))) }),
      i: () => selected && connectTo("", selected, false),
      e: () => selected && apply((w) => wf.setEntry(w, selected)),
      d: () => selected && void deleteStage(selected),
      Delete: () => selected && void deleteStage(selected),
      r: () => selected && setPick({ options: wf.returnTargets(draft, selected), what: `Loop ${selected} back to…`, done: (to) => askLoop(selected, to) }),
      f: () => selected && openDialog((close) => <FinishDialog w={draft} stage={selected} onApply={(edit) => apply(edit)} onClose={close} />),
      Escape: () => (pick ? setPick(undefined) : setSelected(undefined)),
    };
    if (e.shiftKey && e.key === "Tab") step(-1);
    else if (run[e.key]) run[e.key]!();
    else return;
    e.preventDefault();
    e.stopPropagation();
  };

  const stage = selected ? draft.stages[selected] : undefined;
  const stray = wf.strayReturnInputs(draft);
  return (
    <div ref={root} className="workflow" style={visible ? undefined : { display: "none" }} tabIndex={-1} onKeyDown={keys} inert={frozen}>
      <div className="wf-tools">
        <Button size="sm" data-add icon={<Plus size={14} />} onClick={(e) => askStage(e.currentTarget)} tip="Add a stage (a)">Stage</Button>
        <IconButton size="sm" tip="Undo (Ctrl+Z)" icon={<Undo2 size={14} />} disabled={!past.length} onClick={undo} />
        <IconButton size="sm" tip="Redo (Ctrl+Shift+Z)" icon={<Redo2 size={14} />} disabled={!future.length} onClick={redo} />
        <IconButton size="sm" tip="Arrange automatically" icon={<LayoutGrid size={14} />} onClick={() => setPrefs({ workflowPositions: { ...ui().prefs.workflowPositions, [posKey]: {} } })} />
        <IconButton size="sm" tip="Edit as YAML" icon={<Code2 size={14} />} onClick={() => openDialog((close) => <YamlDialog w={draft} fixedName={base?.name} onApply={(next) => (apply(() => next), setSelected(next.entryStage))} onClose={close} />)} />
        <span className="spacer" />
        {dirty && <Badge tone="warning">unsaved</Badge>}
        {base && <Button size="sm" variant="ghost" icon={<History size={14} />} onClick={() => openRuns(f.name, base.name)}>Runs</Button>}
        {base && <Button size="sm" variant="ghost" icon={<Play size={14} />} tip={dirty ? "Runs the saved definition" : undefined} onClick={() => startRun(f.name, base.name, dirty)}>Run…</Button>}
        {base && <IconButton size="sm" variant="danger" tip="Delete…" icon={<Trash2 size={14} />} onClick={() => void deleteItem(f.name, "workflow", base.name).then((ok) => ok && ((live.current.dirty = false), api.close()))} />}
        <Button size="sm" variant="primary" icon={<Save size={14} />} busy={busy} disabled={!dirty} onClick={() => void save()}>Save</Button>
      </div>
      {gone && <Callout tone="warning">This workflow was deleted elsewhere. Saving is refused; copy it as YAML to keep it.</Callout>}
      {changedElsewhere && dirty && (
        <Callout tone="warning" title="This workflow changed in another editor">
          <div className="row wrap">
            <Button size="sm" onClick={reload}>Load the saved version</Button>
            <Button size="sm" onClick={() => setBase(wf.normalize(stored!))}>Keep mine and overwrite on save</Button>
          </div>
        </Callout>
      )}
      <div className="wf-body">
        <aside className="wf-palette">
          <p className="faint">Drag an agent onto the canvas</p>
          {agents.map((a) => (
            <button key={a.name} type="button" draggable onDragStart={(e) => startDrag(e, { kind: "agent", fleet: f.name, name: a.name }, a.name)} onDragEnd={endDrag} onDoubleClick={() => addStage(a.name)}>
              <Bot size={13} /> <span className="truncate">{a.name}</span>
            </button>
          ))}
          <Button size="sm" variant="ghost" icon={<Plus size={13} />} onClick={() => openAutomationItem(f.name, "agent", "")}>New agent</Button>
        </aside>
        <div className="wf-stage">
          <WorkflowGraph
            workflow={draft}
            positions={positions}
            selected={selected}
            pickable={pick?.options}
            onSelect={(id) => {
              if (pick && id) {
                if (!pick.options.includes(id)) return setHint({ text: "That stage is not among the choices", bad: true });
                setPick(undefined);
                return pick.done(id);
              }
              setPick(undefined);
              setSelected(id);
            }}
            onMove={move}
            canConnect={(from, to, loop) => (!from ? true : loop ? wf.returnTargets(draft, from).includes(to) : wf.connectable(draft, from).includes(to) || wf.returnTargets(draft, from).includes(to))}
            onConnect={connectTo}
            onGrow={(from, at, e) => askStage(e, at, from)}
            agentsOf={f.name}
            onDropAgent={addStage}
            onNodeMenu={stageMenu}
            onEdgeMenu={edgeMenu}
            onEdge={(info) => setSelected(info.stage)}
            onPaneMenu={(e, at) => askStage(e, at)}
          />
          {Object.keys(draft.stages).length === 0 && <div className="wf-empty"><GitFork size={22} /><b>Drop an agent here to start the workflow</b><span className="muted">Each stage is an agent; its result goes to the stages you connect it to.</span></div>}
          {pick && <div className="wf-pick"><Crosshair size={14} /> {pick.options.length ? pick.what : "No stage can be chosen"} <Button size="sm" variant="ghost" onClick={() => setPick(undefined)}>Cancel</Button></div>}
        </div>
        <aside className="wf-side">
          {stage && selected ? (
            <StagePane key={selected} w={draft} id={selected} agents={agents} apply={apply} onRename={(to) => (apply((w) => wf.renameStage(w, selected, to)) && (positions[selected] && move({ [to]: positions[selected] }), setSelected(to)))} onPick={setPick} onSelect={setSelected} onDelete={() => void deleteStage(selected)} />
          ) : (
            <div className="item-body">
              <Field label="Workflow name" hint={base ? "Triggers name it, so it stays" : undefined}>
                <Input value={draft.name} disabled={!!base} placeholder="workflow-name" maxLength={1024} onValue={(v) => setDraft({ ...draft, name: v })} />
              </Field>
              <p className="muted">{Object.keys(draft.stages).length === 1 ? "1 stage" : `${Object.keys(draft.stages).length} stages`}{draft.entryStage && `, starting with ${wf.starts(draft).join(", ")}`}. Select one to edit it.</p>
              <p className="faint">Drag from a stage's right edge to send its result on, or from its lower edge to loop back to an earlier stage. Dropping on the empty canvas adds a stage.</p>
            </div>
          )}
        </aside>
      </div>
      <div className={cx("wf-status", (hint?.bad || problem) && "is-bad")}>
        <span className="truncate">{hint?.text || problem || "Click a stage to inspect it, or drag its edge to another stage."}</span>
        <span className="spacer" />
        {stray.length > 0 && <Button size="sm" onClick={() => apply((w) => stray.reduce((n, s) => wf.removeInput(n, s.stage, s.name), w))}>Remove unused feedback ({stray.map((s) => s.name).join(", ")})</Button>}
      </div>
    </div>
  );
}

const NONE: Record<string, XY> = {};

type Apply = (edit: (w: Workflow) => Workflow, done?: string | (() => string)) => boolean;

function StagePane({ w, id, agents, apply, onRename, onPick, onSelect, onDelete }: { w: Workflow; id: string; agents: Agent[]; apply: Apply; onRename: (to: string) => void; onPick: (p: Picking) => void; onSelect: (id: string) => void; onDelete: () => void }) {
  const s = w.stages[id]!;
  const order = wf.stageOrder(w);
  const loops = wf.returnTargets(w, id);
  const upstream = order.filter((x) => x !== id && id !== w.entryStage && !wf.ancestors(w, x).has(id));
  const sources = [{ value: wf.PAYLOAD, label: "Trigger payload" }, ...upstream.map((x) => ({ value: wf.stageRef(x), label: `Result of ${x}` }))];
  const known = agents.some((a) => a.name === s.agent);
  const addInput = (source: string) => {
    let name = "";
    apply((n) => {
      name = wf.inputNameFor(wf.stageOf(n, id), wf.sourceStage(source).stage || "event");
      return wf.bind(n, id, name, source);
    }, () => `${id} reads it as "${name}"`);
  };
  return (
    <div className="item-body">
      <div className="row">
        <Bot size={15} />
        <b className="grow truncate">{id}</b>
        {w.entryStage === id ? <Badge tone="accent">entry</Badge> : <Button size="sm" variant="ghost" onClick={() => apply((n) => wf.setEntry(n, id))}>Make entry</Button>}
        <IconButton size="sm" variant="danger" tip="Remove stage (d)" icon={<Trash2 size={14} />} onClick={onDelete} />
      </div>
      <Field label="Stage ID"><CommitInput value={id} onCommit={(v) => onRename(v.trim())} /></Field>
      <Field label="Run by" error={known ? undefined : `unknown agent "${s.agent}"`}>
        <Select value={s.agent} options={[...(known ? [] : [{ value: s.agent, label: `${s.agent} (missing)` }]), ...agents.map((a) => ({ value: a.name, label: a.name }))]} onValue={(a) => apply((n) => wf.setAgent(n, id, a))} />
      </Field>

      <h4>Receives</h4>
      {Object.keys(s.inputs).sort().map((k) => <InputRow key={k} name={k} from={s.inputs[k]!} onRename={(to) => apply((n) => wf.renameInput(n, id, k, to))} onRemove={() => apply((n) => wf.removeInput(n, id, k))} onSelect={onSelect} />)}
      {Object.keys(s.inputs).length === 0 && <p className="muted">Nothing yet</p>}
      <div className="row">
        <Select value="" options={[{ value: "", label: "Add an input…" }, ...sources]} onValue={(v) => v && addInput(v)} />
        <IconButton size="sm" tip="Pick on the canvas" icon={<Crosshair size={14} />} disabled={!upstream.length} onClick={() => onPick({ options: upstream, what: `${id} reads the result of…`, done: (x) => addInput(wf.stageRef(x)) })} />
      </div>

      <h4>From the previous round</h4>
      <p className="faint">Only there when a decision sent the run back to this stage</p>
      {Object.keys(s.returnInputs).sort().map((k) => <InputRow key={k} previous name={k} from={s.returnInputs[k]!} onRename={(to) => apply((n) => wf.renameInput(n, id, k, to))} onRemove={() => apply((n) => wf.removeInput(n, id, k))} onSelect={onSelect} />)}
      <Select value="" options={[{ value: "", label: "Add feedback…" }, ...order.map((x) => ({ value: wf.previousRef(x), label: `Previous result of ${x}` }))]} onValue={(v) => v && addInput(v)} />

      <h4>Decision</h4>
      {Object.keys(s.routes).length === 0 ? (
        <>
          <p className="muted">None: the run ends when every stage is done.</p>
          <div className="row wrap">
            {loops.length > 0 && <Button size="sm" icon={<GitFork size={13} />} onClick={() => openDialog((close) => <ReviewDialog w={w} stage={id} onApply={apply} onClose={close} />)}>Approve or request changes</Button>}
            <Button size="sm" icon={<Flag size={13} />} onClick={() => openDialog((close) => <FinishDialog w={w} stage={id} onApply={apply} onClose={close} />)}>Finish on a value</Button>
            {loops.length > 0 && <Button size="sm" onClick={() => openDialog((close) => <LoopDialog w={w} from={id} to={loops.at(-1)!} onApply={apply} onClose={close} />)}>Loop back on a value</Button>}
          </div>
        </>
      ) : (
        <>
          <Field label="Field" hint='For a result like {"decision":"approve"}, use output.decision'><CommitInput className="mono" value={s.switchOn} onCommit={(v) => void apply((n) => ({ ...n, stages: { ...n.stages, [id]: { ...n.stages[id]!, switchOn: v.trim() } } }))} /></Field>
          {Object.entries(s.routes).sort(([a], [b]) => (a < b ? -1 : 1)).map(([v, r]) => (
            <div key={v} className={cx("wf-rule", r.returnTo ? "is-loop" : `is-${r.finish}`)}>
              <div className="row">
                <span className="faint">when it is</span>
                <CommitInput value={v} onCommit={(to) => void apply((n) => wf.setRoute(n, id, s.switchOn, to, r, v))} />
                <IconButton size="sm" tip="Remove" icon={<X size={13} />} onClick={() => apply((n) => wf.removeRoute(n, id, v))} />
              </div>
              <div className="row wrap">
                <Select
                  value={r.returnTo ? "loop" : "finish"}
                  options={[{ value: "finish", label: "finish" }, { value: "loop", label: "loop back", disabled: !loops.length }]}
                  onValue={(x) => apply((n) => wf.setRoute(n, id, s.switchOn, v, x === "finish" ? { finish: "succeeded" } : { returnTo: loops.at(-1), maxReturns: 2, onLimit: "needs_attention" }, v))}
                />
                {r.returnTo ? (
                  <>
                    <span className="faint">to</span>
                    <Select value={r.returnTo} options={[...(loops.includes(r.returnTo) ? [] : [{ value: r.returnTo, label: r.returnTo }]), ...loops.map((x) => ({ value: x, label: x }))]} onValue={(x) => apply((n) => wf.setRoute(n, id, s.switchOn, v, { ...r, returnTo: x }, v))} />
                    <span className="faint">at most</span>
                    <CommitInput value={String(r.maxReturns)} inputMode="numeric" className="narrow" onCommit={(x) => void apply((n) => wf.setRoute(n, id, s.switchOn, v, { ...r, maxReturns: Number(x) }, v))} />
                    <span className="faint">times, then</span>
                    <Select value={r.onLimit} options={outcomesAfter} onValue={(x) => apply((n) => wf.setRoute(n, id, s.switchOn, v, { ...r, onLimit: x }, v))} />
                  </>
                ) : (
                  <><span className="faint">as</span><Select value={r.finish} options={outcomes} onValue={(x) => apply((n) => wf.setRoute(n, id, s.switchOn, v, { finish: x }, v))} /></>
                )}
              </div>
            </div>
          ))}
          <div className="row wrap">
            <Button size="sm" icon={<Plus size={13} />} onClick={() => openDialog((close) => <FinishDialog w={w} stage={id} onApply={apply} onClose={close} />)}>Finish on a value</Button>
            {loops.length > 0 && <Button size="sm" icon={<Plus size={13} />} onClick={() => openDialog((close) => <LoopDialog w={w} from={id} to={loops.at(-1)!} onApply={apply} onClose={close} />)}>Loop back on a value</Button>}
          </div>
        </>
      )}
    </div>
  );
}

function InputRow({ name, from, previous, onRename, onRemove, onSelect }: { name: string; from: string; previous?: boolean; onRename: (to: string) => void; onRemove: () => void; onSelect: (id: string) => void }) {
  const src = wf.sourceStage(from);
  return (
    <div className="row wf-input">
      <CommitInput className="mono" value={name} onCommit={(v) => onRename(v)} />
      <span className="faint">{previous ? "↶" : "←"}</span>
      {src.stage ? <button type="button" className="link grow truncate" onClick={() => onSelect(src.stage)}>{src.stage}</button> : <span className="grow muted truncate">trigger payload</span>}
      <IconButton size="sm" tip="Remove" icon={<X size={13} />} onClick={onRemove} />
    </div>
  );
}

// ---- decision dialogs --------------------------------------------------------------

function useForm(onApply: Apply, onClose: () => void) {
  const [problem, setProblem] = useState("");
  const submit = (edit: (w: Workflow) => Workflow) => {
    let thrown = "";
    onApply((w) => {
      try {
        return edit(w);
      } catch (e) {
        thrown = errorText(e);
        return w;
      }
    });
    if (thrown) setProblem(thrown);
    else onClose();
  };
  return { problem, submit };
}

const buttons = (onClose: () => void, submit: () => void, text: string) => (
  <>
    <Button variant="ghost" onClick={onClose}>Cancel</Button>
    <Button variant="primary" onClick={submit}>{text}</Button>
  </>
);

function ReviewDialog({ w, stage, onApply, onClose }: { w: Workflow; stage: string; onApply: Apply; onClose: () => void }) {
  const targets = wf.returnTargets(w, stage);
  const [to, setTo] = useState(targets[0]!);
  const [max, setMax] = useState("2");
  const { problem, submit } = useForm(onApply, onClose);
  const go = () => submit((n) => wf.reviewPreset(n, stage, to, Number(max)));
  return (
    <Dialog title="Approve or request changes" subtitle={`${stage} decides`} size="sm" onClose={onClose} onSubmit={go} footer={buttons(onClose, go, "Add decision")}>
      <p className="muted">Fleet reads output.decision. approve finishes the run. reject sends this agent's result back for revision.</p>
      <Field label="On reject, send feedback back to"><Select value={to} options={targets.map((t) => ({ value: t, label: t }))} onValue={setTo} /></Field>
      <Field label="Maximum returns" hint="A further rejection ends the run with needs_attention." error={problem}><Input data-autofocus inputMode="numeric" value={max} onValue={setMax} /></Field>
    </Dialog>
  );
}

const FIELD_HINT = 'For an agent result like {"decision":"approve"}, use output.decision.';

function FinishDialog({ w, stage, onApply, onClose }: { w: Workflow; stage: string; onApply: Apply; onClose: () => void }) {
  const [field, setField] = useState(w.stages[stage]?.switchOn || "output.decision");
  const [value, setValue] = useState("approve");
  const [outcome, setOutcome] = useState<wf.Outcome>("succeeded");
  const { problem, submit } = useForm(onApply, onClose);
  const go = () => submit((n) => wf.setRoute(n, stage, field, value, { finish: outcome }));
  return (
    <Dialog title="Finish on a value" subtitle={`Choose what happens when ${stage} publishes a result`} size="sm" onClose={onClose} onSubmit={go} footer={buttons(onClose, go, "Add rule")}>
      <Field label="Which output field holds the decision?" hint={FIELD_HINT}><Input className="mono" value={field} onValue={setField} /></Field>
      <Field label="Finish when the value equals" error={problem}><Input data-autofocus value={value} onValue={setValue} /></Field>
      <Field label="Finish outcome"><Select value={outcome} options={outcomes} onValue={setOutcome} /></Field>
    </Dialog>
  );
}

function LoopDialog({ w, from, to, onApply, onClose }: { w: Workflow; from: string; to: string; onApply: Apply; onClose: () => void }) {
  const targets = wf.returnTargets(w, from);
  const fresh = Object.keys(w.stages[from]?.routes ?? {}).length === 0;
  const [field, setField] = useState(w.stages[from]?.switchOn || "output.decision");
  const [value, setValue] = useState("reject");
  const [target, setTarget] = useState(to);
  const [max, setMax] = useState("2");
  const [limit, setLimit] = useState<wf.Outcome>("needs_attention");
  const [feedback, setFeedback] = useState(true);
  const [approve, setApprove] = useState(fresh);
  const { problem, submit } = useForm(onApply, onClose);
  const go = () =>
    submit((w0) => {
      let n = wf.setRoute(w0, from, field, value, { returnTo: target, maxReturns: Number(max), onLimit: limit });
      if (approve) n = wf.setRoute(n, from, field, "approve", { finish: "succeeded" });
      const t = wf.stageOf(n, target);
      if (feedback && !Object.values(t.returnInputs).includes(wf.previousRef(from))) n = wf.bind(n, target, wf.inputNameFor(t, from), wf.previousRef(from));
      return n;
    });
  return (
    <Dialog title="Loop back on a value" subtitle={`When ${from} publishes a result`} size="sm" onClose={onClose} onSubmit={go} footer={buttons(onClose, go, "Add rule")}>
      <Field label="Which output field holds the decision?" hint={FIELD_HINT}><Input className="mono" value={field} onValue={setField} /></Field>
      <Field label="Loop when the value equals" error={problem}><Input data-autofocus value={value} onValue={setValue} /></Field>
      <Field label="Return to stage"><Select value={target} options={targets.map((t) => ({ value: t, label: t }))} onValue={setTarget} /></Field>
      <div className="two">
        <Field label="Maximum returns"><Input inputMode="numeric" value={max} onValue={setMax} /></Field>
        <Field label="After the limit"><Select value={limit} options={outcomesAfter} onValue={setLimit} /></Field>
      </div>
      <label className="check-line"><input type="checkbox" checked={feedback} onChange={(e) => setFeedback(e.target.checked)} /> Give {target} this result as feedback</label>
      {fresh && <label className="check-line"><input type="checkbox" checked={approve} onChange={(e) => setApprove(e.target.checked)} /> Finish when the value is “approve”</label>}
    </Dialog>
  );
}

function YamlDialog({ w, fixedName, onApply, onClose }: { w: Workflow; fixedName?: string; onApply: (w: Workflow) => void; onClose: () => void }) {
  const [text, setText] = useState("");
  const [problem, setProblem] = useState("");
  useEffect(() => void bridge().call<{ yaml: string }>("workflow.yaml", { item: w }).then((r) => setText(r.yaml), (e: unknown) => setProblem(errorText(e))), []);
  const go = async () => {
    try {
      const next = wf.normalize(await bridge().call<Workflow>("workflow.parse", { yaml: text }));
      if (fixedName && next.name !== fixedName) return setProblem(`The name must stay "${fixedName}"`);
      onApply(next);
      onClose();
    } catch (e) {
      setProblem(errorText(e));
    }
  };
  const lines = useMemo(() => Math.min(28, Math.max(12, text.split("\n").length)), [text]);
  return (
    <Dialog title="Workflow as YAML" subtitle="Same as fleet workflow show and apply" size="lg" onClose={onClose} onSubmit={() => void go()} footer={buttons(onClose, () => void go(), "Use this")}>
      <Field error={problem}><TextArea data-autofocus className="mono" rows={lines} value={text} spellCheck={false} onValue={setText} /></Field>
    </Dialog>
  );
}
