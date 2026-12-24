// The workflow editor: stages are dropped on a canvas and connected by
// dragging, decisions route on a stage's result, and the side panel edits what
// the selected stage reads and is told, or the selected decision's cases.
import type { IDockviewPanelProps } from "dockview-react";
import { Bell, Bot, Code2, Crosshair, Download, FileText, GitFork, History, LayoutGrid, Play, Plus, Redo2, Rocket, RotateCcw, Save, Split, Trash2, Undo2, X, Zap } from "lucide-react";
import { Fragment, useEffect, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from "react";
import { bridge, errorText } from "../api/client";
import type { Agent, MutationReply, Workflow, WorkflowBack, WorkflowCase } from "../api/proto.gen";
import { agentDialogs, deleteItem } from "../actions/automation";
import { exportWorkflow } from "../dialogs/workflowFiles";
import { closeGuards } from "../dock/dock";
import { openRuns, openWorkflow } from "../dock/open";
import { withWarnings } from "../lib/instance";
import * as wf from "../lib/workflow";
import * as wt from "../lib/workflowTriggers";
import { useFleet } from "../store/data";
import { hasDialog, notify, setPrefs, ui, usePref } from "../store/ui";
import { Badge, Button, Callout, CommitInput, cx, Empty, Field, IconButton, Input, Select, TextArea, Toggle } from "../ui/basic";
import { endDrag, startDrag } from "../ui/dnd";
import { confirm, Dialog, openMenu, prompt, type MenuItem } from "../ui/overlay";
import { openDialog } from "../store/ui";
import { AgentDialog } from "./automation";
import { SwitchRow } from "./fleet";
import { startRun } from "./runs";
import { AGENTLESS, WorkflowGraph, type EdgeInfo, type XY } from "./workflowGraph";
import { WorkflowTriggers } from "./workflowTriggers";

const OUTCOME: Record<wf.Outcome, string> = { succeeded: "Succeeded", needs_attention: "Needs attention", failed: "Failed" };
const outcomes = wf.OUTCOMES.map((value) => ({ value, label: OUTCOME[value] }));
const outcomesAfter = (["needs_attention", "failed", "succeeded"] as const).map((value) => ({ value, label: OUTCOME[value] }));
const backOutcomes = [...outcomesAfter.map((o) => ({ ...o, label: `end it: ${o.label.toLowerCase()}` })), { value: "continue", label: "go on past it" }];

/** The stages the palette, the toolbar and the menus add without an agent. */
const ADD: { kind: wf.Agentless; label: string; menu: string; heading: string; tip: string; drag: string; does: string; next: string }[] = [
  { kind: "notify", label: "Notify", menu: "Notify me", heading: "Tell you", tip: "A stage that sends you a desktop notification", drag: "A desktop notification. Drag onto a decision to notify on one of its cases, onto a stage to notify once it is done, or onto the canvas", does: "notifies you", next: "Write what it says beside the graph." },
  { kind: "start", label: "Start workflow", menu: "Start workflow", heading: "Hand over", tip: "A stage that starts another workflow of this fleet", drag: "Starts another workflow of this fleet. Drag onto a decision to start it on one of its cases, onto a stage to start it once that stage is done, or onto the canvas", does: "starts a workflow", next: "Choose which one beside the graph." },
];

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
  const workflows = f?.settings?.workflows;
  const [base, setBase] = useState<Workflow | undefined>(() => (stored ? wf.normalize(stored) : undefined));
  const [draft, setDraft] = useState<Workflow>(() => base ?? wf.emptyWorkflow());
  const [past, setPast] = useState<Workflow[]>([]);
  const [future, setFuture] = useState<Workflow[]>([]);
  const [chosen, setSelected] = useState<string | undefined>(base?.entryStage);
  // Undo and others' changes can take the chosen stage or decision away.
  const selected = chosen && (draft.stages[chosen] || draft.decisions[chosen]) ? chosen : undefined;
  const [hint, setHint] = useState<{ text: string; bad?: boolean }>();
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const saving = useRef(false);
  // The last name of a new workflow that the stages starting it can have.
  const lastName = useRef("");
  const [pick, setPick] = useState<Picking>();
  // A case being added on the canvas, until its value is typed.
  const [typing, setTyping] = useState<{ decision: string; preset: Partial<WorkflowCase>; key: number }>();
  const root = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(api.isVisible);
  const posKey = `${params.fleet}/${params.name || "@new"}`;
  const positions = usePref("workflowPositions")[posKey] ?? NONE;
  // Which triggers start it, as changed here: saved with the graph.
  const [links, setLinks] = useState<wt.TriggerLink[]>([]);
  const edited = base ? !wf.same(draft, base) : Object.keys(draft.stages).length > 0 || !!draft.name;
  const dirty = edited || links.length > 0;
  const live = useRef({ draft, base, dirty, links });
  live.current = { draft, base, dirty, links };

  // The stored definition, while it was opened before the fleet was loaded,
  // or while nothing was changed here.
  const changedElsewhere = !!base && !!stored && !wf.same(wf.normalize(stored), base);
  const gone = !!base && !!f && !stored;
  useEffect(() => {
    if (!stored || (base && (!changedElsewhere || edited))) return;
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
      ask: () => {
        const n = live.current.links.length;
        const also = n ? `, and ${n === 1 ? "a trigger change" : `${n} trigger changes`} that ${n === 1 ? "is" : "are"} saved with it` : "";
        return confirm({ title: "Discard unsaved changes?", body: `The workflow "${live.current.draft.name || "New workflow"}" has unsaved changes${also}.`, confirm: "Discard", danger: true });
      },
    });
    return () => void closeGuards.delete(id);
  }, [api.id]);

  useEffect(() => {
    if (!edited || !Object.keys(draft.stages).length) return setProblem("");
    const h = setTimeout(() => void bridge().call<{ error: string }>("workflow.validate", { fleet: params.fleet, item: { ...draft, name: draft.name.trim() || "new" } }).then((r) => setProblem(r.error), () => undefined), 200);
    return () => clearTimeout(h);
  }, [draft, edited, agents, workflows]);

  // The command palette's New agent, while this editor is the active panel.
  const paletteAgent = useRef(() => {});
  useEffect(() => {
    agentDialogs.set(api.id, { fleet: params.fleet, open: () => paletteAgent.current() });
    return () => void agentDialogs.delete(api.id);
  }, [api.id, params.fleet]);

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
  /** `w` under another name: what starts it follows (wf.renameWorkflow). */
  const named = (w: Workflow, name: string): Workflow => {
    const r = wf.renameWorkflow(w, name, (workflows ?? []).map((x) => x.name), lastName.current);
    lastName.current = r.last;
    return r.workflow;
  };
  const undo = () => {
    const prev = past.at(-1);
    if (!prev) return;
    setFuture((x) => [draft, ...x]);
    setPast(past.slice(0, -1));
    setDraft(named(prev, draft.name));
    setPick(undefined);
  };
  const redo = () => {
    const next = future[0];
    if (!next) return;
    setPast((x) => [...x, draft]);
    setFuture(future.slice(1));
    setDraft(named(next, draft.name));
    setPick(undefined);
  };
  const move = (p: Record<string, XY>) => setPrefs({ workflowPositions: { ...ui().prefs.workflowPositions, [posKey]: { ...ui().prefs.workflowPositions[posKey], ...p } } });

  /** Adds a stage run by `agent`; from the handle `handle` of `from` when a
   * connection was dropped on the canvas. */
  const addStage = (agent: string, at?: XY, from?: string, handle?: string) => {
    const id = wf.suggestedStageId(live.current.draft, agent);
    const decision = from && live.current.draft.decisions[from] ? from : undefined;
    // A case dragged onto the canvas runs the stage it made.
    const value = decision && handle?.startsWith("case:") ? handle.slice(5) : undefined;
    const ok = apply((w) => {
      const n = wf.addStage(w, id, agent);
      if (!from) return n;
      if (!decision) return wf.connect(n, from, id).workflow;
      const c = value === undefined ? undefined : n.decisions[decision]?.cases[value];
      return c ? wf.setCase(n, decision, value!, { meaning: c.meaning, to: id }, value) : n;
    }, !from ? `Added ${id}` : !decision ? `${id} reads the result of ${from}` : value !== undefined ? `"${value}" now runs ${id}` : `Added ${id}`);
    if (!ok) return;
    if (at) move({ [id]: at });
    if (decision && value === undefined) return addCase(decision, { to: id });
    setSelected(value !== undefined ? decision : id);
  };
  /** Adds a notify or start stage: from the handle `handle` of `from` when a
   * connection was dropped on the canvas, or the palette's was dropped on it.
   * It reads the result it follows: its message can quote it, or the workflow
   * it starts gets it. */
  const addAgentless = (kind: wf.Agentless, at?: XY, from?: string, handle?: string) => {
    const draft = live.current.draft;
    const { does, next } = ADD.find((a) => a.kind === kind)!;
    const id = kind === "notify" ? wf.suggestedNotifyId(draft) : wf.suggestedStartId(draft);
    const decision = from && draft.decisions[from] ? from : undefined;
    const value = decision && handle?.startsWith("case:") ? handle.slice(5) : undefined;
    const source = decision ? draft.decisions[decision]!.from : from;
    const ok = apply((w) => {
      let n = kind === "notify" ? wf.addNotify(w, id) : wf.addStart(w, id);
      if (source && n.stages[source]) n = wf.bind(n, id, wf.inputNameFor(n.stages[id]!, source), wf.stageRef(source));
      if (!decision) return n;
      const c = value === undefined ? undefined : n.decisions[decision]?.cases[value];
      return c ? wf.setCase(n, decision, value!, { meaning: c.meaning, to: id }, value) : n;
    }, value !== undefined ? `"${value}" now ${does}, by ${id}. ${next}` : from && !decision ? `${id} ${does} once ${from} is done. ${next}` : `Added ${id}: it ${does}. ${next}`);
    if (!ok) return;
    if (at) move({ [id]: at });
    if (decision && value === undefined) return addCase(decision, { to: id });
    setSelected(value !== undefined ? decision : id);
  };
  /** The palette's notify or start stage, dropped on a stage (it follows that
   * stage), on a decision (a new case runs it) or on the canvas. */
  const dropAgentless = (kind: wf.Agentless, at: XY, on?: string) => {
    const draft = live.current.draft;
    addAgentless(kind, at, on && (draft.stages[on] || draft.decisions[on]) ? on : undefined);
  };
  /** The agent form over the editor, which stays as it is; then, once the
   * agent is added, what it was asked for. */
  const newAgent = (then?: (agent: string) => void, why?: string) =>
    openDialog((close) => <AgentDialog fleet={params.fleet} subtitle={why} onClose={close} onAdded={(name) => (setHint({ text: `Added agent ${name}` }), then?.(name))} />);
  /** What to add where a connection from `from` was dropped, or where the
   * canvas was right-clicked: a stage, or a decision. */
  const askStage = (e: MouseEvent | HTMLElement, at?: XY, from?: string, handle?: string) => {
    const draft = live.current.draft;
    const make = () => newAgent((a) => addStage(a, at, from, handle), "It runs the stage you are adding. The workflow stays as it is.");
    const decide = decisionItem(draft, at, from);
    openMenu(e, [
      { heading: "Stage run by" },
      ...agents.map((a) => ({ label: a.name, icon: <Bot size={14} />, run: () => addStage(a.name, at, from, handle) })),
      { separator: true },
      { label: "New agent…", icon: <Plus size={14} />, run: make },
      { separator: true },
      ...ADD.map((a) => ({ label: a.menu, icon: iconOf(a.kind, 14), tip: a.tip, run: () => addAgentless(a.kind, at, from, handle) })),
      ...(decide ? [{ separator: true }, decide] : []),
    ]);
  };
  /** The menu's decision: on the result of the stage a connection came from,
   * or, from the canvas, on a stage to be clicked. */
  const decisionItem = (draft: Workflow, at?: XY, from?: string): MenuItem | undefined => {
    if (!from) return { label: "Decision…", icon: <Split size={14} />, run: () => placeDecision(at) };
    if (!draft.stages[from] || wf.undecidable(from, draft.stages[from])) return undefined;
    const have = wf.decisionAfter(draft, from);
    const legacy = Object.keys(draft.stages[from]!.routes).length > 0;
    return {
      label: "Decision on its result", icon: <Split size={14} />, disabled: !!have || legacy,
      tip: have ? `${from}'s result is decided by ${have}` : legacy ? `${from} has routes of its own: convert them to a decision first` : undefined,
      run: () => void addDecisionOn(from, at && { x: at.x, y: at.y - 31 }),
    };
  };
  paletteAgent.current = () => newAgent(undefined, "It joins the palette: drag it onto the canvas, or choose it for a stage. The workflow stays as it is.");
  const onLinks = (edit: (l: wt.TriggerLink[]) => wt.TriggerLink[]) => {
    const next = edit(live.current.links);
    live.current.links = next;
    setLinks(next);
  };
  const runBy = (id: string, agent: string) => apply((w) => wf.setAgent(w, id, agent), `${id} is run by ${agent}`);
  const deleteStage = async (id: string) => {
    if (await confirm({ title: "Remove stage and its connections?", body: `Remove stage "${id}" from the draft?`, confirm: "Remove", danger: true })) {
      apply((w) => wf.removeStage(w, id));
      setSelected(wf.stageOrder(live.current.draft)[0]);
    }
  };
  const connectTo = (from: string, to: string, loop: boolean) => {
    // It may be the answer to a question asked a few edits ago.
    const draft = live.current.draft;
    if (draft.decisions[to]) {
      if (!from || loop) return setHint({ text: "A decision reads one stage's result: drag from that stage's right edge", bad: true });
      if (apply((w) => wf.setDecisionFrom(w, to, from), `${to} now decides on ${from}'s result`)) setSelected(to);
      return;
    }
    if (!from) {
      const s = draft.stages[to]!;
      if (Object.values(s.inputs).includes(wf.PAYLOAD)) return setHint({ text: `${to} already receives the trigger payload` });
      const name = wf.inputNameFor(s, "event");
      if (apply((w) => wf.bind(w, to, name, wf.PAYLOAD), `${to} receives the trigger payload as "${name}"`)) setSelected(to);
      return;
    }
    if (wf.backTargets(draft, from).includes(to) && (loop || to !== from)) return goBack(from, to);
    if (loop) return setHint({ text: "A way back goes to an earlier stage", bad: true });
    try {
      const r = wf.connect(draft, from, to);
      apply(() => r.workflow, r.already ? `Already connected. ${to} reads this result as "${r.name}".` : `${to} reads this result as "${r.name}". Rename the input beside the graph.`);
      setSelected(to);
    } catch (e) {
      setHint({ text: errorText(e), bad: true });
    }
  };
  /** The decision on a stage's result, added when it has none. */
  const decisionFor = (stage: string): string | undefined => {
    const draft = live.current.draft;
    const why = wf.undecidable(stage, draft.stages[stage]);
    if (why) {
      setHint({ text: why, bad: true });
      return undefined;
    }
    if (Object.keys(draft.stages[stage]!.routes).length) {
      setSelected(stage);
      setHint({ text: `${stage} has routes of its own: convert them to a decision first`, bad: true });
      return undefined;
    }
    return wf.decisionAfter(draft, stage) ?? addDecisionOn(stage);
  };
  /** A way back from a stage is a case of the decision on its result. */
  const askReturn = (from: string, to: string) => {
    const id = decisionFor(from);
    if (id) addCase(id, { returnTo: to });
  };
  /** A line back from a stage: a case of the decision on its result when it
   * has one; otherwise the stage goes back every time it is done. */
  const goBack = (from: string, to: string) => {
    const draft = live.current.draft;
    if (wf.decisionAfter(draft, from) || Object.keys(draft.stages[from]?.routes ?? {}).length) return askReturn(from, to);
    let back: WorkflowBack | undefined;
    const set = (w: Workflow) => {
      const n = wf.setBack(w, from, to);
      back = n.stages[from]!.back;
      return n;
    };
    if (apply(set, () => `${from} ${wf.backText(from, back!)}. Change that beside the graph.`)) setSelected(from);
  };
  /** Finishing the run on a value is a case too. */
  const askFinish = (stage: string) => {
    const id = decisionFor(stage);
    if (id) addCase(id, { finish: "succeeded" });
  };
  /** The approve / request changes pair, for a decision that reviews work. */
  const askReview = (stage: string) => {
    const id = decisionFor(stage);
    if (id) openDialog((close) => <ReviewDialog w={live.current.draft} decision={id} onApply={apply} onClose={close} />);
  };
  /** Adds a decision on a stage's result and selects it: at `at`, or right of
   * the stage. */
  const addDecisionOn = (stage: string, at?: XY): string | undefined => {
    let id = "";
    const ok = apply((w) => {
      const r = wf.addDecision(w, stage);
      id = r.id;
      return r.workflow;
    }, () => `Decision ${id} reads ${stage}'s result. ${wf.waits(live.current.draft.stages[stage]) ? `Add a case for each way that run may end: ${wf.ENDINGS.join(", ")}` : "Add a case for each value its agent may choose"}.`);
    if (!ok) return undefined;
    const next = positions[stage];
    const place = at ?? (next && { x: next.x + 300, y: next.y });
    if (place) move({ [id]: place });
    setSelected(id);
    return id;
  };
  /** The stages a new decision may read. */
  const undecided = (draft: Workflow) => wf.stageOrder(draft).filter((s) => !wf.undecidable(s, draft.stages[s]) && !wf.decisionAfter(draft, s) && !Object.keys(draft.stages[s]!.routes).length);
  const noUndecided = (draft: Workflow) => setHint({ text: Object.keys(draft.stages).length ? "Every stage's result is decided already" : "Add a stage first: a decision routes on a stage's result", bad: true });
  /** A decision dropped on a stage decides on its result. Dropped elsewhere,
   * it goes where it was dropped, on the stage clicked next. */
  const placeDecision = (at?: XY, stage?: string) => {
    const draft = live.current.draft;
    if (stage) {
      const why = wf.undecidable(stage, draft.stages[stage]);
      if (why) return setHint({ text: why, bad: true });
      const have = wf.decisionAfter(draft, stage);
      if (have) return setSelected(have), setHint({ text: `${stage}'s result is decided by ${have}: add a case to it` });
      return void addDecisionOn(stage);
    }
    const free = undecided(draft);
    if (!free.length) return noUndecided(draft);
    if (free.length === 1) return void addDecisionOn(free[0]!, at);
    setPick({ options: free, what: "Which stage's result does it decide on? Click it.", done: (s) => void addDecisionOn(s, at) });
  };
  const addDecision = () => {
    const draft = live.current.draft;
    const free = undecided(draft);
    const why = selected && wf.undecidable(selected, draft.stages[selected]);
    if (why) return setHint({ text: why, bad: true });
    if (selected && draft.stages[selected]) {
      const have = wf.decisionAfter(draft, selected);
      if (have) return setSelected(have), setHint({ text: `${selected}'s result is decided by ${have}: add a case to it` });
      return void addDecisionOn(selected);
    }
    if (!free.length) return noUndecided(draft);
    setPick({ options: free, what: "Which stage's result decides? Click it.", done: (s) => void addDecisionOn(s) });
  };
  const askCase = (decision: string, preset: Partial<CaseForm>, was?: string) => {
    setSelected(decision);
    openDialog((close) => <CaseDialog w={live.current.draft} decision={decision} preset={preset} was={was} onApply={(edit, say) => apply(edit, say)} onClose={close} />);
  };
  /** A case added on the canvas: a row of the decision where its value is
   * typed, doing what `preset` says (by default, finishing the run). */
  const addCase = (decision: string, preset: Partial<WorkflowCase> = {}) => {
    const d = live.current.draft.decisions[decision];
    if (!d) return;
    setSelected(decision);
    setTyping({ decision, preset, key: Date.now() });
    setHint({ text: `Type the value ${d.from || "its stage"}'s agent writes in ${d.field} for it: Enter adds the case, Esc leaves it` });
  };
  /** A value typed in a decision: the new case's, or a new value for `was`. */
  const caseValue = (decision: string, value: string, was?: string): string => {
    const d = live.current.draft.decisions[decision];
    if (!d) return "This decision no longer exists";
    const c = was === undefined ? wf.caseOf(typing?.decision === decision ? typing.preset : {}) : d.cases[was];
    if (!c) return `There is no case "${was}" any more`;
    let why = "";
    const ok = apply((w) => {
      try {
        // A way back gives the stage this result as feedback, as its dialog does.
        return wf.setCase(w, decision, value, c, was, was === undefined && !!c.returnTo);
      } catch (e) {
        why = errorText(e);
        throw e;
      }
    }, was !== undefined ? `"${was}" is now "${value}"` : `${decision}: "${value}" ${wf.caseText(d, c)}${c.to || c.returnTo ? "" : ". Drag its port to a stage to run that stage instead."}`);
    if (ok && was === undefined) setTyping(undefined);
    return why;
  };
  const connectCase = (decision: string, value: string | undefined, to: string, loop: boolean) => {
    const draft = live.current.draft;
    const d = draft.decisions[decision];
    if (!d) return;
    if (!draft.stages[to]) return setHint({ text: "Drag a case to a stage", bad: true });
    const back = wf.decisionReturnTargets(draft, decision).includes(to);
    if (loop) {
      if (!back) return setHint({ text: `A way back goes to ${d.from} or a stage before it`, bad: true });
      return addCase(decision, { returnTo: to });
    }
    const forward = wf.forwardTargets(draft, decision).includes(to);
    const was = value === undefined ? undefined : d.cases[value];
    if (value !== undefined && was) {
      setSelected(decision);
      if (was.to === to || forward) return void apply((w) => wf.setCase(w, decision, value, { meaning: was.meaning, to }, value), `"${value}" now runs ${to}`);
      // An earlier stage: the case goes back there, with this result as feedback.
      const max = was.maxReturns || 2;
      if (back) return void apply((w) => wf.setCase(w, decision, value, { meaning: was.meaning, returnTo: to, maxReturns: max, onLimit: was.onLimit || "needs_attention" }, value, true), `"${value}" now goes back to ${to}, at most ${max} times`);
    } else if (forward || back) return addCase(decision, forward ? { to } : { returnTo: to });
    setHint({ text: `${to} cannot follow this decision: choose a stage after ${d.from} that no other decision leads to, or ${d.from} or a stage before it to go back`, bad: true });
  };

  const save = async () => {
    if (saving.current) return;
    let name = draft.name.trim();
    if (!name) {
      name = (await prompt({ title: "Save workflow", label: "Workflow name", hint: "It cannot be renamed later: triggers name it", maxLength: 1024, submit: "Save" })) ?? "";
      if (!name) return;
    }
    const sent = live.current.draft;
    const item = named(sent, name);
    // Trigger changes are saved with the graph, or neither is.
    const linked = live.current.links;
    saving.current = true;
    setBusy(true);
    try {
      const r = await bridge().call<Partial<MutationReply> | null>("workflow.save", { fleet: params.fleet, item, base: base ?? null, triggers: wt.linksToSend(linked) });
      const also = linked.length ? ` with ${linked.length === 1 ? "1 trigger change" : `${linked.length} trigger changes`}` : "";
      notify(r?.warnings?.length ? "warning" : "success", withWarnings(`Saved ${name}${also}`, r?.warnings));
      setHint(undefined);
      if (base) {
        const kept = r?.state?.fleets[params.fleet]?.settings?.workflows.find((w) => w.name === name);
        const next = kept ? wf.normalize(kept) : item;
        setBase(next);
        if (live.current.draft === sent) setDraft(next);
        onLinks((l) => l.filter((x) => !linked.includes(x)));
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
    if (draft.decisions[id]) return decisionMenu(e, id);
    const s = draft.stages[id]!;
    const forward = wf.connectable(draft, id);
    if (wf.isAgentless(s)) {
      return openMenu(e, [
        { label: wf.waits(s) ? "Send how that run ended to" : wf.isStart(s) ? "Send which run it started to" : "Send what it said to", icon: <Zap size={14} />, disabled: !forward.length, items: forward.map((t) => ({ label: t, run: () => connectTo(id, t, false) })) },
        { label: "Receive the trigger payload", disabled: Object.values(s.inputs).includes(wf.PAYLOAD), run: () => connectTo("", id, false) },
        ...(wf.waits(s) && !wf.decisionAfter(draft, id) ? [{ label: "Decide on how that run ended", icon: <Split size={14} />, run: () => void addDecisionOn(id) }] : []),
        { label: "Make entry stage", disabled: draft.entryStage === id, run: () => apply((w) => wf.setEntry(w, id)) },
        { separator: true },
        { label: "Remove stage…", icon: <Trash2 size={14} />, hint: "d", danger: true, run: () => void deleteStage(id) },
      ]);
    }
    const decision = wf.decisionAfter(draft, id);
    const legacy = Object.keys(s.routes).length > 0;
    const items: MenuItem[] = [
      { label: "Send its result to", icon: <Zap size={14} />, disabled: !forward.length, items: forward.map((t) => ({ label: t, run: () => connectTo(id, t, false) })) },
      { label: "Receive the trigger payload", disabled: Object.values(s.inputs).includes(wf.PAYLOAD), run: () => connectTo("", id, false) },
      { label: "Receive a previous round's result of", items: wf.stageOrder(draft).map((t) => ({ label: t, run: () => apply((w) => wf.bind(w, id, wf.inputNameFor(w.stages[id]!, t), wf.previousRef(t))) })) },
      legacy
        ? { label: "Convert its routes to a decision", icon: <Split size={14} />, run: () => convert(id) }
        : decision
          ? { label: `Open decision ${decision}`, icon: <Split size={14} />, run: () => setSelected(decision) }
          : { label: "Decide on its result", icon: <Split size={14} />, hint: "D", run: () => void addDecisionOn(id) },
      { label: "Finish the run on a value…", hint: "f", disabled: legacy, run: () => askFinish(id) },
      { label: "Approve or request changes…", disabled: legacy || !!s.back || !wf.returnTargets(draft, id).length, run: () => askReview(id) },
      s.back
        ? { label: `Stop going back to ${s.back.to}`, icon: <RotateCcw size={14} />, run: () => apply((w) => wf.removeBack(w, id), `${id} no longer goes back`) }
        : { label: "Go back every time to", icon: <RotateCcw size={14} />, disabled: legacy || !!decision, items: wf.backTargets(draft, id).map((t) => ({ label: t === id ? `${t} (run it again)` : t, run: () => goBack(id, t) })) },
      { separator: true },
      { label: "Run by", icon: <Bot size={14} />, items: [...agents.map((a) => ({ label: a.name, checked: a.name === s.agent, run: () => apply((w) => wf.setAgent(w, id, a.name)) })), { separator: true }, { label: "New agent…", icon: <Plus size={14} />, run: () => newAgent((a) => runBy(id, a), `It runs ${id}. The workflow stays as it is.`) }] },
      { label: "Make entry stage", disabled: draft.entryStage === id, run: () => apply((w) => wf.setEntry(w, id)) },
      { separator: true },
      { label: "Remove stage…", icon: <Trash2 size={14} />, hint: "d", danger: true, run: () => void deleteStage(id) },
    ];
    openMenu(e, items);
  };
  const decisionMenu = (e: MouseEvent, id: string) => {
    const d = draft.decisions[id]!;
    openMenu(e, [
      { label: "Add a case", icon: <Plus size={14} />, hint: "n", run: () => addCase(id) },
      { label: "Approve or request changes…", disabled: !wf.decisionReturnTargets(draft, id).length, run: () => openDialog((close) => <ReviewDialog w={draft} decision={id} onApply={apply} onClose={close} />) },
      { label: "Decides on the result of", items: wf.stageOrder(draft).map((t) => ({ label: t, checked: t === d.from, run: () => apply((w) => wf.setDecisionFrom(w, id, t)) })) },
      { separator: true },
      { label: "Remove decision…", icon: <Trash2 size={14} />, hint: "d", danger: true, run: () => void deleteDecision(id) },
    ]);
  };
  const convert = (stage: string) => {
    let id = "";
    if (apply((w) => {
      const r = wf.convertRoutes(w, stage);
      id = r.id;
      return r.workflow;
    }, () => `${stage}'s routes are now decision ${id}: same field, values and limits`)) setSelected(id);
  };
  const deleteDecision = async (id: string) => {
    if (await confirm({ title: "Remove decision?", body: `Remove decision "${id}" and its cases? The stages it leads to stay, and then run whenever their inputs are there.`, confirm: "Remove", danger: true })) {
      apply((w) => wf.removeDecision(w, id));
      setSelected(live.current.draft.decisions[id] ? id : undefined);
    }
  };
  const edgeMenu = (e: MouseEvent, info: EdgeInfo) => {
    setSelected(info.stage);
    if (info.kind === "decides") return decisionMenu(e, info.stage);
    if (info.kind === "back") {
      return openMenu(e, [
        { label: "Edit the way back…", run: () => setSelected(info.stage) },
        { label: "Remove the way back", icon: <X size={14} />, danger: true, run: () => apply((w) => wf.removeBack(w, info.stage), `${info.stage} no longer goes back`) },
      ]);
    }
    if (info.kind === "case") {
      const v = info.names[0]!;
      return openMenu(e, [
        { label: `Edit "${v}"…`, run: () => askCase(info.stage, {}, v) },
        { label: `Remove "${v}"`, icon: <X size={14} />, danger: true, run: () => apply((w) => wf.removeCase(w, info.stage, v)) },
      ]);
    }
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
    const order = wf.graphLevels(draft).flat();
    const stage = selected && draft.stages[selected] ? selected : undefined;
    const at = selected ? order.indexOf(selected) : -1;
    const step = (d: number) => order.length && setSelected(order[Math.max(0, Math.min(order.length - 1, at + d))]);
    const run: Record<string, () => void> = {
      ArrowDown: () => step(1), j: () => step(1), Tab: () => step(1), ArrowUp: () => step(-1), k: () => step(-1),
      a: () => askStage(root.current!.querySelector<HTMLElement>("[data-add]")!),
      s: () => void save(), H: () => base && openRuns(f.name, base.name),
      c: () => stage && setPick({ options: wf.connectable(draft, stage), what: `Send ${stage}'s result to…`, done: (to) => connectTo(stage, to, false) }),
      b: () => stage && setPick({ options: wf.stageOrder(draft), what: `Send a previous result back to ${stage} from…`, done: (src) => apply((w) => wf.bind(w, stage, wf.inputNameFor(wf.stageOf(w, stage), src), wf.previousRef(src))) }),
      i: () => stage && connectTo("", stage, false),
      e: () => stage && apply((w) => wf.setEntry(w, stage)),
      D: addDecision,
      n: () => selected && draft.decisions[selected] && addCase(selected),
      d: () => selected && void (draft.decisions[selected] ? deleteDecision(selected) : deleteStage(selected)),
      Delete: () => selected && void (draft.decisions[selected] ? deleteDecision(selected) : deleteStage(selected)),
      r: () => stage && setPick({ options: wf.backTargets(draft, stage), what: `Send ${stage}'s run back to…`, done: (to) => goBack(stage, to) }),
      f: () => stage && askFinish(stage),
      Escape: () => (pick ? setPick(undefined) : setSelected(undefined)),
    };
    if (e.shiftKey && e.key === "Tab") step(-1);
    else if (run[e.key]) run[e.key]!();
    else return;
    e.preventDefault();
    e.stopPropagation();
  };

  const stage = selected ? draft.stages[selected] : undefined;
  const decision = selected ? draft.decisions[selected] : undefined;
  const pane: StagePaneProps | undefined = stage && selected ? {
    w: draft, id: selected, apply, onPick: setPick, onSelect: setSelected, onDelete: () => void deleteStage(selected),
    onRename: (to) => {
      if (!apply((w) => wf.renameStage(w, selected, to))) return;
      if (positions[selected]) move({ [to]: positions[selected] });
      setSelected(to);
    },
  } : undefined;
  const stray = wf.strayReturnInputs(draft);
  const nStages = Object.keys(draft.stages).length;
  const nDecisions = Object.keys(draft.decisions).length;
  const single = !draft.instancePerStage;
  const setSingle = (on: boolean) => apply((w) => ({ ...w, instancePerStage: !on }), on ? "Its stages share one instance" : "Each stage gets an instance of its own");
  return (
    <div ref={root} className="workflow" style={visible ? undefined : { display: "none" }} tabIndex={-1} onKeyDown={keys} inert={frozen}>
      <div className="wf-tools">
        <Button size="sm" data-add icon={<Plus size={14} />} onClick={(e) => askStage(e.currentTarget)} tip="Add a stage (a)">Stage</Button>
        <Button size="sm" data-add-decision icon={<Split size={14} />} onClick={addDecision} tip="Route on a stage's result (D)">Decision</Button>
        {ADD.map((a) => (
          <Button key={a.kind} size="sm" {...{ [`data-add-${a.kind}`]: true }} icon={iconOf(a.kind, 14)} onClick={() => addAgentless(a.kind, undefined, selected)} tip={`${a.tip}: after the selected stage, or on a new case of the selected decision`}>{a.label}</Button>
        ))}
        <IconButton size="sm" tip="Undo (Ctrl+Z)" icon={<Undo2 size={14} />} disabled={!past.length} onClick={undo} />
        <IconButton size="sm" tip="Redo (Ctrl+Shift+Z)" icon={<Redo2 size={14} />} disabled={!future.length} onClick={redo} />
        <IconButton size="sm" tip="Arrange automatically" icon={<LayoutGrid size={14} />} onClick={() => setPrefs({ workflowPositions: { ...ui().prefs.workflowPositions, [posKey]: {} } })} />
        <IconButton size="sm" tip={!base ? "Export: save it first" : dirty ? "Export the saved workflow, with the agents it runs and the triggers that start it" : "Export, with the agents it runs and the triggers that start it"} data-export-workflow icon={<Download size={14} />} disabled={!base} onClick={() => base && void exportWorkflow(f.name, base.name)} />
        <IconButton size="sm" tip="Edit as YAML" icon={<Code2 size={14} />} onClick={() => openDialog((close) => <YamlDialog w={draft} fixedName={base?.name} onApply={(next) => (apply(() => next), setSelected(next.entryStage))} onClose={close} />)} />
        <label className="wf-toggle" data-tip={single ? "A run creates one instance and runs every stage there, each in a session of its own" : "Each stage runs in an instance of its own"}>
          <Toggle label="Single instance" checked={single} onChange={setSingle} />
          Single instance
        </label>
        <span className="spacer" />
        {dirty && <Badge tone="warning">unsaved</Badge>}
        {base && <Button size="sm" variant="ghost" icon={<History size={14} />} onClick={() => openRuns(f.name, base.name)}>Runs</Button>}
        {base && <Button size="sm" variant="ghost" icon={<Play size={14} />} tip={dirty ? "Runs the saved definition" : undefined} onClick={() => startRun(f.name, base.name, dirty)}>Run…</Button>}
        {base && <IconButton size="sm" variant="danger" tip="Delete…" icon={<Trash2 size={14} />} onClick={() => void deleteItem(f.name, "workflow", base.name).then((ok) => ok && ((live.current.dirty = false), api.close()))} />}
        <Button size="sm" variant="primary" icon={<Save size={14} />} busy={busy} disabled={!dirty} tip={links.length ? "Saves the workflow and its pending trigger changes together" : undefined} onClick={() => void save()}>Save</Button>
      </div>
      {gone && <Callout tone="warning">This workflow was deleted elsewhere. Saving is refused; copy it as YAML to keep it.</Callout>}
      {changedElsewhere && edited && (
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
          <Button size="sm" variant="ghost" icon={<Plus size={13} />} data-new-agent tip="Add an agent without leaving the workflow" onClick={() => paletteAgent.current()}>New agent</Button>
          <p className="faint">Route on a result</p>
          <button type="button" className="wf-palette-decision" draggable data-tip="Drag onto a stage to decide on its result" onDragStart={(e) => startDrag(e, { kind: "decision", fleet: f.name }, "Decision")} onDragEnd={endDrag} onClick={addDecision}>
            <Split size={13} /> <span className="truncate">Decision</span>
          </button>
          {ADD.map((a) => (
            <Fragment key={a.kind}>
              <p className="faint">{a.heading}</p>
              <button type="button" className={`is-agentless is-${a.kind}`} draggable {...{ [`data-palette-${a.kind}`]: true }} data-tip={a.drag} onDragStart={(e) => startDrag(e, { kind: a.kind, fleet: f.name }, a.label)} onDragEnd={endDrag} onDoubleClick={() => addAgentless(a.kind)}>
                {iconOf(a.kind, 13)} <span className="truncate">{a.label}</span>
              </button>
            </Fragment>
          ))}
        </aside>
        <div className="wf-stage">
          <WorkflowGraph
            workflow={draft}
            positions={positions}
            selected={selected}
            pickable={pick?.options}
            onSelect={(id) => {
              if (pick && id) {
                if (!pick.options.includes(id)) return setHint({ text: "That is not among the choices", bad: true });
                setPick(undefined);
                return pick.done(id);
              }
              setPick(undefined);
              setSelected(id);
            }}
            onMove={move}
            canConnect={(from, to, loop, handle) => {
              if (!from) return !!draft.stages[to];
              const d = draft.decisions[from];
              if (d) {
                if (!draft.stages[to]) return false;
                const back = wf.decisionReturnTargets(draft, from).includes(to);
                if (loop) return back;
                const was = handle?.startsWith("case:") ? d.cases[handle.slice(5)] : undefined;
                return was?.to === to || wf.forwardTargets(draft, from).includes(to) || back;
              }
              if (draft.decisions[to]) return !loop && !wf.undecidable(from, draft.stages[from]);
              return loop ? wf.returnTargets(draft, from).includes(to) : wf.connectable(draft, from).includes(to) || wf.returnTargets(draft, from).includes(to);
            }}
            onConnect={connectTo}
            onCaseConnect={connectCase}
            onGrow={(from, at, e, handle) => askStage(e, at, from, handle)}
            agentsOf={f.name}
            onDropAgent={addStage}
            onDropDecision={placeDecision}
            onDropAgentless={dropAgentless}
            newCase={typing && draft.decisions[typing.decision] ? typing : undefined}
            onAddCase={(id) => addCase(id)}
            onCaseValue={caseValue}
            onCaseCancel={() => (setTyping(undefined), setHint(undefined))}
            onNodeMenu={stageMenu}
            onEdgeMenu={edgeMenu}
            onEdge={(info) => setSelected(info.stage)}
            onPaneMenu={(e, at) => askStage(e, at)}
          />
          {nStages === 0 && <div className="wf-empty"><GitFork size={22} /><b>Drop an agent here to start the workflow</b><span className="muted">Each stage is an agent; its result goes to the stages you connect it to, or to a decision that picks one of them.</span></div>}
          {pick && <div className="wf-pick"><Crosshair size={14} /> {pick.options.length ? pick.what : "No stage can be chosen"} <Button size="sm" variant="ghost" onClick={() => setPick(undefined)}>Cancel</Button></div>}
        </div>
        <aside className="wf-side">
          <WorkflowTriggers f={f} stored={base?.name} name={draft.name.trim()} links={links} onLinks={onLinks} current={() => live.current.links} say={(text, bad) => setHint({ text, bad })} />
          {decision && selected ? (
            <DecisionPane key={selected} w={draft} id={selected} apply={apply} onRename={(to) => (apply((w) => wf.renameDecision(w, selected, to)) && (positions[selected] && move({ [to]: positions[selected] }), setSelected(to)))} onCase={(preset, was) => askCase(selected, preset, was)} onReview={() => openDialog((close) => <ReviewDialog w={draft} decision={selected} onApply={apply} onClose={close} />)} onSelect={setSelected} onDelete={() => void deleteDecision(selected)} />
          ) : pane && wf.isNotify(stage) ? (
            <NotifyPane key={selected} {...pane} />
          ) : pane && wf.isStart(stage) ? (
            <StartPane key={selected} {...pane} workflows={(workflows ?? []).map((w) => w.name)} onOpen={(name) => openWorkflow(f.name, name)} />
          ) : pane && selected ? (
            <StagePane key={selected} {...pane} agents={agents} onNewAgent={() => newAgent((a) => runBy(selected, a), `It runs ${selected}. The workflow stays as it is.`)} onDecide={() => void addDecisionOn(selected)} onConvert={() => convert(selected)} />
          ) : (
            <div className="item-body">
              <Field label="Workflow name" hint={base ? "Triggers name it, so it stays" : undefined}>
                <Input value={draft.name} disabled={!!base} placeholder="workflow-name" maxLength={1024} onValue={(v) => setDraft(named(draft, v))} />
              </Field>
              <SwitchRow
                label="Single instance"
                hint={single ? "A run creates one instance and every stage runs there, each in a session of its own: stages start without waiting for an instance and share its workspace, even those that run at the same time. Agents that run elsewhere, on another backend or cluster, share one there." : "Each stage gets an instance of its own, created when it starts and destroyed once it is done."}
                checked={single}
                onChange={setSingle}
              />
              <Field label="Memory limit (GB)" hint="While this workflow's own active runs use more memory than this, a new run waits to start, and so does a stage that needs a new instance; they go, oldest run first, once there is room. Blank is no limit.">
                <CommitInput
                  data-memory-limit
                  inputMode="decimal"
                  value={wf.memoryLimitText(draft)}
                  placeholder="No limit"
                  validate={(v) => {
                    const gb = wf.parseMemoryLimit(v);
                    return typeof gb === "string" ? gb : "";
                  }}
                  onCommit={(v) => {
                    const gb = wf.parseMemoryLimit(v);
                    if (typeof gb === "number") apply((w) => ({ ...w, memoryLimitGb: gb }), gb ? `Runs of ${draft.name || "this workflow"} wait while its runs use more than ${gb} GB` : "No memory limit");
                  }}
                />
              </Field>
              <Field label="Stage timeout" hint={`How long each stage may take, from when it is ready to go, before the run fails: 12h, 90m or 1h30m. Blank is the default, ${wf.formatMinutes(wf.DEFAULT_STAGE_TIMEOUT_MINUTES)}. Raising it gives running stages the time.`}>
                <CommitInput
                  data-stage-timeout
                  value={wf.stageTimeoutText(draft)}
                  placeholder={`${wf.formatMinutes(wf.DEFAULT_STAGE_TIMEOUT_MINUTES)} (default)`}
                  validate={(v) => {
                    const minutes = wf.parseStageTimeout(v);
                    return typeof minutes === "string" ? minutes : "";
                  }}
                  onCommit={(v) => {
                    const minutes = wf.parseStageTimeout(v);
                    if (typeof minutes === "number")
                      apply((w) => ({ ...w, stageTimeoutMinutes: minutes }), `Each stage of ${draft.name || "this workflow"} may take ${wf.formatMinutes(minutes || wf.DEFAULT_STAGE_TIMEOUT_MINUTES)}${minutes ? "" : " (the default)"}`);
                  }}
                />
              </Field>
              <ReturnsField w={draft} apply={apply} onSelect={setSelected} />
              <p className="muted">{nStages === 1 ? "1 stage" : `${nStages} stages`}{nDecisions ? `, ${nDecisions === 1 ? "1 decision" : `${nDecisions} decisions`}` : ""}{draft.entryStage && `, starting with ${wf.starts(draft).join(", ")}`}. Select one to edit it.</p>
              <p className="faint">Drag from a stage's right edge to send its result on. Add a decision to run one of several stages depending on what the agent answers: click its “+ case” to add one, and drag each case's port to the stage it runs. A Notify stage sends you a desktop notification, often on one case of a decision; a Start workflow stage starts another workflow of the fleet. Dropping on the empty canvas adds any of them.</p>
            </div>
          )}
        </aside>
      </div>
      <div className={cx("wf-status", (hint ? hint.bad : problem) && "is-bad")}>
        <span className="truncate" data-status>{hint?.text || problem || "Click a stage or decision to inspect it, or drag its edge to another stage."}</span>
        <span className="spacer" />
        {stray.length > 0 && <Button size="sm" onClick={() => apply((w) => stray.reduce((n, s) => wf.removeInput(n, s.stage, s.name), w))}>Remove unused feedback ({stray.map((s) => s.name).join(", ")})</Button>}
      </div>
    </div>
  );
}

const NONE: Record<string, XY> = {};

const iconOf = (kind: wf.Agentless, size: number) => {
  const { Icon } = AGENTLESS[kind];
  return <Icon size={size} />;
};

type Apply = (edit: (w: Workflow) => Workflow, done?: string | (() => string)) => boolean;

/** The stage agent select's choice that opens the agent form: agent names are trimmed, so none is this. */
const NEW_AGENT = " new agent";

/** What the pane of any stage gets. */
interface StagePaneProps {
  w: Workflow;
  id: string;
  apply: Apply;
  onRename: (to: string) => void;
  onPick: (p: Picking) => void;
  onSelect: (id: string) => void;
  onDelete: () => void;
}

function StagePane({ w, id, agents, apply, onRename, onPick, onSelect, onDelete, onDecide, onConvert, onNewAgent }: StagePaneProps & { agents: Agent[]; onDecide: () => void; onConvert: () => void; onNewAgent: () => void }) {
  const s = w.stages[id]!;
  const order = wf.stageOrder(w);
  const loops = wf.returnTargets(w, id);
  const upstream = order.filter((x) => x !== id && id !== w.entryStage && !wf.ancestors(w, x).has(id));
  const sources = [{ value: wf.PAYLOAD, label: "Trigger payload" }, ...upstream.map((x) => ({ value: wf.stageRef(x), label: `Result of ${x}` }))];
  const known = agents.some((a) => a.name === s.agent);
  const decision = wf.decisionAfter(w, id);
  const guards = wf.guardsOf(w, id);
  const addInput = (source: string) => {
    let name = "";
    apply((n) => {
      name = wf.inputNameFor(wf.stageOf(n, id), wf.sourceStage(source).stage || "event");
      return wf.bind(n, id, name, source);
    }, () => `${id} reads it as "${name}"`);
  };
  const promptBytes = new TextEncoder().encode(s.prompt).length;
  return (
    <div className="item-body">
      <div className="row">
        <Bot size={15} />
        <b className="grow truncate">{id}</b>
        {w.entryStage === id ? <Badge tone="accent">entry</Badge> : <Button size="sm" variant="ghost" onClick={() => apply((n) => wf.setEntry(n, id))}>Make entry</Button>}
        <IconButton size="sm" variant="danger" tip="Remove stage (d)" icon={<Trash2 size={14} />} onClick={onDelete} />
      </div>
      <GuardNote verb="Runs" guards={guards} onSelect={onSelect} />
      <Field label="Stage ID"><CommitInput value={id} onCommit={(v) => onRename(v.trim())} /></Field>
      <Field label="Run by" error={known ? undefined : `unknown agent "${s.agent}"`}>
        <Select value={s.agent} options={[...(known ? [] : [{ value: s.agent, label: `${s.agent} (missing)` }]), ...agents.map((a) => ({ value: a.name, label: a.name })), { value: NEW_AGENT, label: "New agent…" }]} onValue={(a) => (a === NEW_AGENT ? onNewAgent() : apply((n) => wf.setAgent(n, id, a)))} />
      </Field>
      <Field
        label={<><FileText size={13} /> Stage instructions <span className="faint">(optional)</span></>}
        hint={`What this stage should do, given to its agent each time it runs here. Another stage run by ${s.agent} gets its own; ${s.agent}'s system prompt stays as it is.`}
        error={promptBytes > wf.MAX_PROMPT ? `${promptBytes} bytes: keep it to ${wf.MAX_PROMPT}` : undefined}
      >
        <CommitInput multiline data-stage-prompt value={s.prompt} placeholder={"e.g. Read the request and decide what it needs.\nCtrl+Enter or leaving the field keeps it."} onCommit={(v) => void apply((n) => wf.setPrompt(n, id, v), "Stage instructions kept")} />
      </Field>

      <h4>Receives</h4>
      {Object.keys(s.inputs).sort().map((k) => <InputRow key={k} name={k} from={s.inputs[k]!} onRename={(to) => apply((n) => wf.renameInput(n, id, k, to))} onRemove={() => apply((n) => wf.removeInput(n, id, k))} onSelect={onSelect} />)}
      {Object.keys(s.inputs).length === 0 && <p className="muted">{guards.length ? "Nothing but the decision that runs it" : "Nothing yet"}</p>}
      <div className="row">
        <Select value="" options={[{ value: "", label: "Add an input…" }, ...sources]} onValue={(v) => v && addInput(v)} />
        <IconButton size="sm" tip="Pick on the canvas" icon={<Crosshair size={14} />} disabled={!upstream.length} onClick={() => onPick({ options: upstream, what: `${id} reads the result of…`, done: (x) => addInput(wf.stageRef(x)) })} />
      </div>

      <h4>From the previous round</h4>
      <p className="faint">Only there when the run came back to this stage</p>
      {Object.keys(s.returnInputs).sort().map((k) => <InputRow key={k} previous name={k} from={s.returnInputs[k]!} onRename={(to) => apply((n) => wf.renameInput(n, id, k, to))} onRemove={() => apply((n) => wf.removeInput(n, id, k))} onSelect={onSelect} />)}
      <Select value="" options={[{ value: "", label: "Add feedback…" }, ...order.map((x) => ({ value: wf.previousRef(x), label: `Previous result of ${x}` }))]} onValue={(v) => v && addInput(v)} />

      <h4>After it</h4>
      {decision ? (
        <div className="wf-rule is-to">
          <div className="row"><Split size={13} /><span className="grow">Decision <button type="button" className="link" onClick={() => onSelect(decision)}>{decision}</button> reads <code>{w.decisions[decision]!.field}</code></span></div>
          {Object.entries(w.decisions[decision]!.cases).sort(([a], [b]) => (a < b ? -1 : 1)).map(([v, c]) => <div key={v} className="faint"><code>{v}</code> {wf.caseText(w.decisions[decision]!, c)}</div>)}
        </div>
      ) : s.back ? (
        <BackRule w={w} id={id} apply={apply} />
      ) : Object.keys(s.routes).length === 0 ? (
        <>
          <p className="muted">Every stage that reads its result runs; the run ends when every stage is done.</p>
          <div className="row wrap">
            <Button size="sm" icon={<Split size={13} />} onClick={onDecide}>Decide on its result</Button>
            <Select value="" options={[{ value: "", label: "Go back every time to…" }, ...wf.backTargets(w, id).map((x) => ({ value: x, label: x === id ? `${x} (run it again)` : x }))]} onValue={(x) => x && apply((n) => wf.setBack(n, id, x), () => `${id} goes back to ${x} every time, at most ${wf.BACK_LIMIT}×`)} />
          </div>
        </>
      ) : (
        <>
          <Callout tone="info" title="Routes of this stage">
            <div className="row wrap"><span className="grow">Older routes on the stage itself. A decision node does the same and more: forward cases, meanings for the agent.</span><Button size="sm" icon={<Split size={13} />} onClick={onConvert}>Convert to a decision</Button></div>
          </Callout>
          <Field label="Field" hint='For a result like {"decision":"…"}, use output.decision'><CommitInput className="mono" value={s.switchOn} onCommit={(v) => void apply((n) => ({ ...n, stages: { ...n.stages, [id]: { ...n.stages[id]!, switchOn: v.trim() } } }))} /></Field>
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
        </>
      )}
      <BriefPreview w={w} stage={id} title={`What ${s.agent} is told at ${id}`} />
    </div>
  );
}

/** When a stage that decisions lead to runs: when one of them chooses it. */
function GuardNote({ verb, guards, onSelect }: { verb: string; guards: wf.Guard[]; onSelect: (id: string) => void }) {
  if (!guards.length) return null;
  const join = (parts: ReactNode[], sep: string) => parts.reduce<ReactNode[]>((a, c, i) => (i ? [...a, sep, c] : [c]), []);
  return (
    <p className="wf-guard">
      {verb} only when{" "}
      {join(
        guards.map((g) => (
          <span key={g.decision}>
            <button type="button" className="link" onClick={() => onSelect(g.decision)}>{g.decision}</button> is {join(g.cases.map((c) => <code key={c}>{c}</code>), " or ")}
          </span>
        )),
        ", or ",
      )}
    </p>
  );
}

/** A stage's way back: where it goes, how often, and what then. */
function BackRule({ w, id, apply }: { w: Workflow; id: string; apply: Apply }) {
  const b = w.stages[id]!.back!;
  const targets = wf.backTargets(w, id);
  const set = (o: { to?: string; maxReturns?: number; onLimit?: string }) => apply((n) => wf.setBack(n, id, o.to ?? b.to, o));
  return (
    <div className="wf-rule is-loop" data-back>
      <div className="row">
        <RotateCcw size={13} />
        <span className="grow">{b.to === id ? "Runs again" : "Goes back"} every time it is done</span>
        <IconButton size="sm" tip="Remove the way back" icon={<X size={13} />} onClick={() => apply((n) => wf.removeBack(n, id), `${id} no longer goes back`)} />
      </div>
      <div className="row wrap">
        <span className="faint">to</span>
        <Select value={b.to} options={[...(targets.includes(b.to) ? [] : [{ value: b.to, label: b.to }]), ...targets.map((x) => ({ value: x, label: x === id ? `${x} (itself)` : x }))]} onValue={(x) => set({ to: x })} />
        <span className="faint">at most</span>
        <CommitInput value={String(b.maxReturns)} inputMode="numeric" className="narrow" onCommit={(x) => void set({ maxReturns: Number(x) })} />
        <span className="faint">times, then</span>
        <Select value={b.onLimit} options={backOutcomes} onValue={(x) => set({ onLimit: x })} />
      </div>
      <p className="faint">{!wf.isAgentless(w.stages[b.to]) && `${b.to === id ? "It gets its own" : `${b.to} gets its`} result as feedback. `}A decision that leads here ends the loop by choosing another case. To go back only on some results, remove this and decide on its result.</p>
    </div>
  );
}

/** The pane of a stage without an agent: what it does, `children`, and what it
 * reads to do it. `said` is what to say of an input just added. */
function AgentlessPane({ w, id, apply, onRename, onPick, onSelect, onDelete, kind, verb, said, about, children }: StagePaneProps & { kind: wf.Agentless; verb: string; said: (input: string) => string; about: string; children: ReactNode }) {
  const s = w.stages[id]!;
  const order = wf.stageOrder(w);
  const upstream = order.filter((x) => x !== id && id !== w.entryStage && !wf.ancestors(w, x).has(id));
  const sources = [{ value: wf.PAYLOAD, label: "Trigger payload" }, ...upstream.map((x) => ({ value: wf.stageRef(x), label: `Result of ${x}` }))];
  const guards = wf.guardsOf(w, id);
  const names = Object.keys(s.inputs).sort();
  const addInput = (source: string) => {
    let name = "";
    apply((n) => {
      name = wf.inputNameFor(wf.stageOf(n, id), wf.sourceStage(source).stage || "event");
      return wf.bind(n, id, name, source);
    }, () => said(name));
  };
  return (
    <div className="item-body">
      <div className="row">
        {iconOf(kind, 15)}
        <b className="grow truncate">{id}</b>
        {w.entryStage === id ? <Badge tone="accent">entry</Badge> : <Button size="sm" variant="ghost" onClick={() => apply((n) => wf.setEntry(n, id))}>Make entry</Button>}
        <IconButton size="sm" variant="danger" tip="Remove stage (d)" icon={<Trash2 size={14} />} onClick={onDelete} />
      </div>
      <GuardNote verb={verb} guards={guards} onSelect={onSelect} />
      <Field label="Stage ID"><CommitInput value={id} onCommit={(v) => onRename(v.trim())} /></Field>
      {children}

      <h4>Receives</h4>
      {names.map((k) => <InputRow key={k} name={k} from={s.inputs[k]!} onRename={(to) => apply((n) => wf.renameInput(n, id, k, to))} onRemove={() => apply((n) => wf.removeInput(n, id, k))} onSelect={onSelect} />)}
      {names.length === 0 && <p className="muted">{guards.length ? "Nothing but the decision that runs it" : "Nothing yet"}</p>}
      <div className="row">
        <Select value="" options={[{ value: "", label: "Add an input…" }, ...sources]} onValue={(v) => v && addInput(v)} />
        <IconButton size="sm" tip="Pick on the canvas" icon={<Crosshair size={14} />} disabled={!upstream.length} onClick={() => onPick({ options: upstream, what: `${id} reads the result of…`, done: (x) => addInput(wf.stageRef(x)) })} />
      </div>
      <p className="faint">{about}</p>
      {s.back && (
        <>
          <h4>After it</h4>
          <BackRule w={w} id={id} apply={apply} />
        </>
      )}
    </div>
  );
}

/** A notify stage: what it says, and what it reads to say it. */
function NotifyPane(p: StagePaneProps) {
  const { w, id, apply } = p;
  const s = w.stages[id]!;
  const names = Object.keys(s.inputs).sort();
  // The latest message, which a field being typed in may have just changed.
  const insert = (name: string) => apply((n) => wf.setMessage(n, id, `${(n.stages[id]?.notify?.message ?? "").trimEnd()} {{${name}}}`.trimStart()), `Inserted {{${name}}}: add a field after it, like {{${name}.summary}}`);
  const example = names[0] ? `${names[0]} needs you: {{${names[0]}.summary}}` : "The run needs you";
  return (
    <AgentlessPane {...p} kind="notify" verb="Notifies" said={(name) => `${id} reads it as "${name}": say {{${name}}} in its message`} about={'It needs no agent or instance: it is done as soon as it runs. What it said is its result, {"message": "…"}, for the stages that read it.'}>
      <Field
        label={<><Bell size={13} /> Message</>}
        hint={`A desktop notification titled ${w.name || "with the workflow's name"}, also kept with the run. {{name}} is one of the inputs below, {{name.field}} a field of it. Empty, it says the run reached ${id}.`}
        error={wf.messageProblem(s) || undefined}
      >
        <CommitInput multiline data-notify-message value={s.notify?.message ?? ""} placeholder={`e.g. ${example}\nCtrl+Enter or leaving the field keeps it.`} onCommit={(v) => void apply((n) => wf.setMessage(n, id, v), "Message kept")} />
      </Field>
      {names.length > 0 && (
        <div className="wf-placeholders">
          <span className="faint">Insert</span>
          {names.map((n) => <button key={n} type="button" onClick={() => insert(n)}>{`{{${n}}}`}</button>)}
        </div>
      )}
    </AgentlessPane>
  );
}

/** A start stage: the workflow it starts, one of the fleet's `workflows` or
 * this one, and what it hands to it. */
function StartPane({ workflows, onOpen, ...p }: StagePaneProps & { workflows: string[]; onOpen: (workflow: string) => void }) {
  const { w, id, apply } = p;
  const target = w.stages[id]!.start?.workflow ?? "";
  const wait = wf.waits(w.stages[id]);
  const self = target === w.name.trim();
  const there = workflows.includes(target);
  return (
    <AgentlessPane {...p} kind="start" verb="Starts it" said={(name) => `${target || "The workflow it starts"} gets it as "${name}" in its trigger payload`} about={wait
      ? 'It needs no agent or instance. It is done once the run it started has ended, however it ended, or fails at the stage timeout. Its result is {"workflow": "…", "run_id": "…", "status": "succeeded", "result": {…}}: a decision may read its status, or a field of its result.'
      : 'It needs no agent or instance, and does not wait for the run it starts: it is done once that run has started. Its result says which run that is, {"workflow": "…", "run_id": "…"}, for the stages that read it.'}>
      <Field
        label={<><Rocket size={13} /> Workflow it starts</>}
        hint="A workflow of this fleet. Its trigger payload is the inputs below, as one JSON object."
        error={!target ? "Choose one: it cannot be saved without" : !self && !there ? `This fleet has no workflow "${target}": choose another, or it cannot be saved` : undefined}
      >
        <div className="row">
          <Select data-start-workflow value={target} options={wf.startOptions(workflows, w.name, target)} onValue={(x) => apply((n) => wf.setStartWorkflow(n, id, x), `${id} starts ${x}`)} />
          {there && !self && <Button size="sm" variant="ghost" onClick={() => onOpen(target)}>Open</Button>}
        </div>
      </Field>
      <SwitchRow
        label="Wait for it to end"
        hint={wait ? `${id} is done once that run has ended, and gets what it returns. Stopping this run stops that one too.` : `${id} is done as soon as that run has started. The two runs go on separately.`}
        checked={wait}
        onChange={(on) => void apply((n) => wf.setStartWait(n, id, on), on ? `${id} waits for the run it starts` : `${id} does not wait for the run it starts`)}
      />
    </AgentlessPane>
  );
}

/** What a run ends with as its result: what a stage of another workflow that
 * waits for the run gets. */
function ReturnsField({ w, apply, onSelect }: { w: Workflow; apply: Apply; onSelect: (id: string) => void }) {
  const names = Object.keys(w.returns).sort();
  const sources = [...wf.stageOrder(w).map((x) => ({ value: wf.stageRef(x), label: `Result of ${x}` })), { value: wf.PAYLOAD, label: "Trigger payload" }];
  return (
    <Field label="Returns" hint={`${names.length ? "A run's result is these, by name; a stage that did not run is left out." : "A run's result is that of the stage that ends it. Choose results here to return those instead."} A stage of another workflow that waits for the run gets it.`}>
      <div className="col" data-returns>
      {names.map((k) => <InputRow key={k} name={k} from={w.returns[k]!} onRename={(to) => apply((n) => wf.renameReturn(n, k, to))} onRemove={() => apply((n) => wf.removeReturn(n, k), `A run no longer returns ${k}`)} onSelect={onSelect} />)}
      <Select value="" options={[{ value: "", label: "Return a result…" }, ...sources]} onValue={(v) => v && apply((n) => wf.addReturn(n, v), "Added to what a run returns")} />
      </div>
    </Field>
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

// ---- decisions ---------------------------------------------------------------------

const ACTIONS: { value: wf.CaseAction; label: string }[] = [
  { value: "to", label: "Run a stage" },
  { value: "finish", label: "Finish the run" },
  { value: "return", label: "Go back to a stage" },
];

function DecisionPane({ w, id, apply, onRename, onCase, onReview, onSelect, onDelete }: { w: Workflow; id: string; apply: Apply; onRename: (to: string) => void; onCase: (preset: Partial<CaseForm>, was?: string) => void; onReview: () => void; onSelect: (id: string) => void; onDelete: () => void }) {
  const d = w.decisions[id]!;
  const order = wf.stageOrder(w);
  const forward = wf.forwardTargets(w, id);
  const back = wf.decisionReturnTargets(w, id);
  const cases = Object.entries(d.cases).sort(([a], [b]) => (a < b ? -1 : 1));
  const change = (v: string, c: Partial<WorkflowCase>, say?: string) => apply((n) => wf.setCase(n, id, v, { ...d.cases[v]!, ...c }, v), say);
  const stageOptions = (have: string, list: string[]) => [...(have && !list.includes(have) ? [{ value: have, label: w.stages[have] ? `${have} (not allowed here)` : `${have} (missing)` }] : []), ...list.map((x) => ({ value: x, label: x }))];
  const example = d.field.split(".").reduceRight<unknown>((v, k) => ({ [k]: v }), cases[0]?.[0] ?? "…");
  return (
    <div className="item-body">
      <div className="row">
        <Split size={15} />
        <b className="grow truncate">{id}</b>
        <Badge tone="info">decision</Badge>
        <IconButton size="sm" variant="danger" tip="Remove decision (d)" icon={<Trash2 size={14} />} onClick={onDelete} />
      </div>
      <p className="faint">Fleet reads one field of a stage's result and takes exactly one case. That stage's agent is told every case, what it means and what it does.</p>
      <Field label="Decision ID"><CommitInput value={id} onCommit={(v) => onRename(v.trim())} /></Field>
      <Field label="Decides on the result of" error={w.stages[d.from] ? undefined : `stage "${d.from}" no longer exists`}>
        <div className="row">
          <Select value={d.from} options={stageOptions(d.from, order)} onValue={(x) => apply((n) => wf.setDecisionFrom(n, id, x))} />
          {w.stages[d.from] && <Button size="sm" variant="ghost" onClick={() => onSelect(d.from)}>Open</Button>}
        </div>
      </Field>
      <Field label={wf.waits(w.stages[d.from]) ? "Field of its result" : "Field its agent sets"} hint={wf.waits(w.stages[d.from]) ? <><code className="mono">status</code> is how the run ended: {wf.ENDINGS.join(", ")}. <code className="mono">result.…</code> is a field of what it returned.</> : <>Its result must hold <code className="mono">{JSON.stringify(example)}</code> with one of the values below.</>}>
        <CommitInput className="mono" data-decision-field value={d.field} validate={(v) => (wf.FIELD.test(v.trim().replace(/^output\./, "")) ? "" : "Use a name like next_step, or a path like triage.next_step")} onCommit={(v) => void apply((n) => wf.setField(n, id, v))} />
      </Field>

      <h4>Cases</h4>
      {cases.length === 0 && (
        <Callout tone="warning">
          No cases yet. Add one for each value the agent may choose.
          {back.length > 0 && <div className="row wrap"><Button size="sm" variant="ghost" onClick={onReview}>Approve or request changes…</Button></div>}
        </Callout>
      )}
      {cases.map(([v, c]) => {
        const action = wf.actionOf(c);
        const target = c.to || c.returnTo;
        const stale = !!target && !w.stages[target];
        return (
          <div key={v} className={cx("wf-rule", c.to ? "is-to" : c.returnTo ? "is-loop" : `is-${c.finish}`)} data-case={v}>
            <div className="row">
              <span className="faint">when it is</span>
              <CommitInput className="mono" value={v} validate={(x) => wf.caseValueProblem(d, x, v)} onCommit={(x) => void apply((n) => wf.setCase(n, id, x, c, v))} />
              <IconButton size="sm" tip="Edit in a dialog" icon={<FileText size={13} />} onClick={() => onCase({}, v)} />
              <IconButton size="sm" tip="Remove case" icon={<X size={13} />} onClick={() => apply((n) => wf.removeCase(n, id, v))} />
            </div>
            <CommitInput value={c.meaning} placeholder="Meaning: when should the agent choose it?" onCommit={(x) => void apply((n) => wf.setCase(n, id, v, { ...c, meaning: x.trim() }, v))} />
            <div className="row wrap">
              <span className="faint">then</span>
              <Select
                value={action}
                options={ACTIONS.map((a) => ({ ...a, disabled: (a.value === "to" && !forward.length && !c.to) || (a.value === "return" && !back.length) }))}
                onValue={(x) => change(v, x === "to" ? { to: forward[0] ?? "", finish: "", returnTo: "" } : x === "return" ? { to: "", finish: "", returnTo: back.at(-1) ?? "", maxReturns: 2, onLimit: "needs_attention" } : { to: "", returnTo: "", finish: "succeeded" })}
              />
              {action === "to" && <Select value={c.to} options={stageOptions(c.to, forward)} onValue={(x) => change(v, { to: x }, `${v} runs ${x}`)} />}
              {action === "finish" && <Select value={c.finish} options={outcomes} onValue={(x) => change(v, { finish: x })} />}
              {action === "return" && (
                <>
                  <Select value={c.returnTo} options={stageOptions(c.returnTo, back)} onValue={(x) => change(v, { returnTo: x })} />
                  <span className="faint">at most</span>
                  <CommitInput value={String(c.maxReturns)} inputMode="numeric" className="narrow" onCommit={(x) => void apply((n) => wf.setCase(n, id, v, { ...c, maxReturns: Number(x) }, v))} />
                  <span className="faint">times, then</span>
                  <Select value={c.onLimit} options={outcomesAfter} onValue={(x) => change(v, { onLimit: x })} />
                </>
              )}
            </div>
            {stale && <p className="field-error">Stage {target} no longer exists: choose where this case goes</p>}
            {action === "to" && c.to && w.stages[c.to] && <button type="button" className="link faint" onClick={() => onSelect(c.to)}>Open {c.to}</button>}
          </div>
        );
      })}
      <div className="row wrap">
        <Button size="sm" icon={<Plus size={13} />} data-add-case onClick={() => onCase({})}>Add a case</Button>
        <span className="faint">or click “+ case” on the canvas</span>
      </div>
      {w.stages[d.from] && <BriefPreview w={w} stage={d.from} title={`What ${w.stages[d.from]!.agent} is told at ${d.from}`} open />}
    </div>
  );
}

/** A case as its dialog edits it. */
export interface CaseForm {
  value: string;
  meaning: string;
  action: wf.CaseAction;
  to: string;
  finish: wf.Outcome;
  returnTo: string;
  max: string;
  onLimit: wf.Outcome;
  feedback: boolean;
}

function CaseDialog({ w, decision, preset, was, onApply, onClose }: { w: Workflow; decision: string; preset: Partial<CaseForm>; was?: string; onApply: Apply; onClose: () => void }) {
  const d = w.decisions[decision]!;
  const old = was !== undefined ? d.cases[was] : undefined;
  const forward = wf.forwardTargets(w, decision);
  const back = wf.decisionReturnTargets(w, decision);
  const initial: CaseForm = {
    value: was ?? "",
    meaning: old?.meaning ?? "",
    action: preset.returnTo ? "return" : preset.to ? "to" : old ? wf.actionOf(old) : forward.length ? "to" : "finish",
    to: preset.to ?? old?.to ?? forward[0] ?? "",
    finish: ((old?.finish as wf.Outcome) || "succeeded"),
    returnTo: preset.returnTo ?? old?.returnTo ?? back.at(-1) ?? "",
    max: String(old?.maxReturns || 2),
    onLimit: ((old?.onLimit as wf.Outcome) || "needs_attention"),
    feedback: true,
    ...preset,
  };
  const [f, setF] = useState(initial);
  const [problem, setProblem] = useState("");
  const set = (p: Partial<CaseForm>) => (setF({ ...f, ...p }), setProblem(""));
  const go = () => {
    const value = f.value;
    const c = f.action === "to" ? { to: f.to } : f.action === "return" ? { returnTo: f.returnTo, maxReturns: Number(f.max), onLimit: f.onLimit } : { finish: f.finish };
    let thrown = "";
    const ok = onApply((n) => {
      try {
        if (f.action === "to" && !f.to) throw new wf.EditError("Choose the stage it runs");
        if (f.action === "return" && !f.returnTo) throw new wf.EditError("Choose the stage it goes back to");
        return wf.setCase(n, decision, value, { meaning: f.meaning.trim(), ...c }, was, f.feedback);
      } catch (e) {
        thrown = errorText(e);
        throw e;
      }
    }, () => `${decision}: "${value}" ${f.action === "to" ? `runs ${f.to}` : f.action === "return" ? `goes back to ${f.returnTo}` : `finishes the run`}`);
    if (ok) onClose();
    else setProblem(thrown);
  };
  const stageOpts = (list: string[], have: string) => [...(have && !list.includes(have) ? [{ value: have, label: `${have} (not allowed here)` }] : []), ...list.map((x) => ({ value: x, label: x }))];
  return (
    <Dialog title={was !== undefined ? `Case "${was}"` : "Add a case"} subtitle={`When ${d.from} sets ${d.field} to…`} size="sm" onClose={onClose} onSubmit={go} footer={buttons(onClose, go, was !== undefined ? "Change case" : "Add case")}>
      <Field label="Value" hint={`The exact text ${d.from}'s agent writes in ${d.field}`} error={problem}>
        <Input data-autofocus data-case-value className="mono" value={f.value} placeholder="e.g. book" onValue={(v) => set({ value: v })} />
      </Field>
      <Field label="Meaning" hint="Tells the agent when to choose it. Shown to it with what the case does.">
        <TextArea data-case-meaning rows={2} value={f.meaning} placeholder="e.g. The request has an address and dates" onValue={(v) => set({ meaning: v })} />
      </Field>
      <Field label="Then">
        <Select data-case-action value={f.action} options={ACTIONS.map((a) => ({ ...a, disabled: (a.value === "to" && !forward.length && !f.to) || (a.value === "return" && !back.length) }))} onValue={(v) => set({ action: v })} />
      </Field>
      {f.action === "to" && <Field label="Stage it runs" hint="Only this case's stage runs; the other cases' stages are skipped. It gets the deciding stage's result as an input."><Select data-case-to value={f.to} options={stageOpts(forward, f.to)} onValue={(v) => set({ to: v })} /></Field>}
      {f.action === "finish" && <Field label="The run ends as"><Select value={f.finish} options={outcomes} onValue={(v) => set({ finish: v })} /></Field>}
      {f.action === "return" && (
        <>
          <Field label="Go back to"><Select value={f.returnTo} options={stageOpts(back, f.returnTo)} onValue={(v) => set({ returnTo: v })} /></Field>
          <div className="two">
            <Field label="At most"><Input inputMode="numeric" value={f.max} onValue={(v) => set({ max: v })} /></Field>
            <Field label="Then the run ends as"><Select value={f.onLimit} options={outcomesAfter} onValue={(v) => set({ onLimit: v })} /></Field>
          </div>
          {!wf.isAgentless(w.stages[f.returnTo]) && <label className="check-line"><input type="checkbox" checked={f.feedback} onChange={(e) => set({ feedback: e.target.checked })} /> Give {f.returnTo || "it"} this result as feedback</label>}
        </>
      )}
    </Dialog>
  );
}

/** Two cases for a decision that reviews work: approve finishes the run,
 * reject sends it back, with this result as feedback, a bounded number of
 * times. Offered, never assumed. */
function ReviewDialog({ w, decision, onApply, onClose }: { w: Workflow; decision: string; onApply: Apply; onClose: () => void }) {
  const d = w.decisions[decision]!;
  const back = wf.decisionReturnTargets(w, decision);
  const [to, setTo] = useState(back.filter((s) => s !== d.from).at(-1) ?? back.at(-1) ?? "");
  const [max, setMax] = useState("2");
  const [problem, setProblem] = useState("");
  const go = () => {
    let thrown = "";
    const ok = onApply((n) => {
      try {
        let x = wf.setCase(n, decision, "approve", { meaning: "The work is ready: nothing needs to change.", finish: "succeeded" });
        x = wf.setCase(x, decision, "reject", { meaning: "Something must change: say what in your result.", returnTo: to, maxReturns: Number(max), onLimit: "needs_attention" }, undefined, true);
        return x;
      } catch (e) {
        thrown = errorText(e);
        throw e;
      }
    }, `${decision}: approve finishes the run, reject goes back to ${to}`);
    if (ok) onClose();
    else setProblem(thrown);
  };
  return (
    <Dialog title="Approve or request changes" subtitle={`Two cases for ${decision}, on ${d.from}'s ${d.field}`} size="sm" onClose={onClose} onSubmit={go} footer={buttons(onClose, go, "Add both cases")}>
      <p className="muted"><code>approve</code> finishes the run as succeeded. <code>reject</code> sends the run back, with {d.from}'s result as feedback.</p>
      <Field label="Who makes the changes" error={problem}><Select value={to} options={back.map((x) => ({ value: x, label: x }))} onValue={setTo} /></Field>
      <Field label="At most" hint="Then the run ends as needs attention"><Input inputMode="numeric" value={max} onValue={setMax} /></Field>
    </Dialog>
  );
}

/** What each visit of a stage is told besides where its inputs are, as the
 * daemon builds it. */
function BriefPreview({ w, stage, title, open }: { w: Workflow; stage: string; title: string; open?: boolean }) {
  const [text, setText] = useState<string>();
  useEffect(() => {
    const h = setTimeout(() => void bridge().call<{ text: string }>("workflow.brief", { item: { ...w, name: w.name || "new" }, stage }).then((r) => setText(r.text), () => setText(undefined)), 200);
    return () => clearTimeout(h);
  }, [w, stage]);
  return (
    <details className="wf-brief" open={open}>
      <summary>{title}</summary>
      <pre className="code" data-brief>{text === undefined ? "…" : text || "Only where its inputs are and where to publish its result."}</pre>
      <p className="faint">After the trigger's prompt and where its inputs are. The agent's system prompt is passed apart, unchanged. A command without ${"{PROMPT}"} finds the same in $FLEET_WORKFLOW_CONTEXT.</p>
    </details>
  );
}

const buttons = (onClose: () => void, submit: () => void, text: string) => (
  <>
    <Button variant="ghost" onClick={onClose}>Cancel</Button>
    <Button variant="primary" onClick={submit}>{text}</Button>
  </>
);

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
