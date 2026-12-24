// The workflow graph: what may connect to what, and where stages are drawn
// (internal/tui/workflow_controls.go, workflow_graph.go). The daemon checks
// the whole definition; these rules keep the editor from offering what it
// would refuse.
import type { Workflow, WorkflowBack, WorkflowCase, WorkflowDecision, WorkflowRoute, WorkflowStage } from "../api/proto.gen";

export const PAYLOAD = "run.trigger_payload";
export const STAGE_ID = /^[a-zA-Z_][a-zA-Z0-9_-]*$/;
export const OUTCOMES = ["succeeded", "needs_attention", "failed"] as const;
export type Outcome = (typeof OUTCOMES)[number];

const ref = (kind: "stages" | "previous", s: string) => `${kind}.${s}.output`;
export const stageRef = (s: string) => ref("stages", s);
export const previousRef = (s: string) => ref("previous", s);

/** The stage a source reads, "" for the trigger payload. */
export function sourceStage(source: string): { kind: "payload" | "stage" | "previous"; stage: string } {
  const m = /^(stages|previous)\.(.+)\.output$/.exec(source);
  if (m) return { kind: m[1] === "stages" ? "stage" : "previous", stage: m[2]! };
  return { kind: "payload", stage: "" };
}

export const clone = <T>(v: T): T => structuredClone(v);

/** The largest memory limit a workflow takes, in GB (fleet.MaxWorkflowMemoryLimitGB). */
export const MAX_MEMORY_GB = 65536;

/** A memory limit as typed, in GB: blank or 0 is none. A string says what is wrong. */
export function parseMemoryLimit(text: string): number | string {
  const t = text.trim().replace(/\s*gb$/i, "");
  if (!t) return 0;
  const gb = Number(t);
  if (!Number.isFinite(gb) || gb < 0 || gb > MAX_MEMORY_GB) return `Enter a number of GB from 0 (no limit) to ${MAX_MEMORY_GB}`;
  return gb;
}

/** A workflow's memory limit as the editor shows it: "" for none. */
export const memoryLimitText = (w: Workflow): string => (w.memoryLimitGb > 0 ? String(w.memoryLimitGb) : "");

/** How long a stage may take when its workflow sets no timeout (fleet.DefaultWorkflowStageTimeout), in minutes. */
export const DEFAULT_STAGE_TIMEOUT_MINUTES = 12 * 60;

/** The longest stage timeout a workflow takes, in minutes (fleet.MaxWorkflowStageTimeoutMinutes). */
export const MAX_STAGE_TIMEOUT_MINUTES = 30 * 24 * 60;

/** A number of minutes as 12h, 1h30m or 45m (fleet.FormatTimeout). */
export function formatMinutes(minutes: number): string {
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  return h && m ? `${h}h${m}m` : h ? `${h}h` : `${m}m`;
}

/**
 * A stage timeout as typed, in minutes, like fleet.ParseStageTimeout: 12h, 90m,
 * 1h30m or a number of minutes. Blank or 0 is the default. A string says what
 * is wrong.
 */
export function parseStageTimeout(text: string): number | string {
  const t = text.trim().toLowerCase();
  const m = /^(?:(\d+)\s*h)?\s*(?:(\d+)\s*m?)?$/.exec(t);
  const bad = `Enter a time such as 12h, 90m or 1h30m, up to ${formatMinutes(MAX_STAGE_TIMEOUT_MINUTES)} (blank for the default, ${formatMinutes(DEFAULT_STAGE_TIMEOUT_MINUTES)})`;
  if (!m || (t && !m[1] && !m[2])) return bad;
  const minutes = Number(m[1] ?? 0) * 60 + Number(m[2] ?? 0);
  return minutes > MAX_STAGE_TIMEOUT_MINUTES ? bad : minutes;
}

/** A workflow's stage timeout as the editor shows it: "" for the default. */
export const stageTimeoutText = (w: Workflow): string => (w.stageTimeoutMinutes > 0 ? formatMinutes(w.stageTimeoutMinutes) : "");

export function emptyWorkflow(name = ""): Workflow {
  return { name, entryStage: "", stages: {}, decisions: {}, instancePerStage: false, memoryLimitGb: 0, stageTimeoutMinutes: 0, returns: {} };
}

export function newStage(agent: string): WorkflowStage {
  return { agent, prompt: "", inputs: {}, returnInputs: {}, switchOn: "", routes: {} };
}

// ---- stages without an agent -------------------------------------------------------

/** What a stage the daemon does itself is (fleet.WorkflowStage.Agentless). */
export type Agentless = "notify" | "start";
export const agentless = (s: WorkflowStage | undefined): Agentless | undefined => (s?.start ? "start" : s?.notify ? "notify" : undefined);
/** It has no agent, instructions or feedback, and needs no instance. */
export const isAgentless = (s: WorkflowStage | undefined): boolean => !!agentless(s);

/** Why nothing decides on a stage's result, or "". */
export function undecidable(stage: string, s: WorkflowStage | undefined): string {
  switch (agentless(s)) {
    case "notify":
      return `${stage} notifies you: its result is only what it said, so nothing decides on it`;
    case "start":
      return s!.start!.wait ? "" : `${stage} starts a workflow without waiting for it: its result is only which run it started, so nothing decides on it`;
  }
  return "";
}

const refuseDecision = (w: Workflow, stage: string) => {
  const why = undecidable(stage, stageOf(w, stage));
  if (why) throw new EditError(why);
};

// ---- notify stages -----------------------------------------------------------------

/** A notify stage tells the user instead of running an agent
 * (internal/fleet/workflow_notify.go). */
export const isNotify = (s: WorkflowStage | undefined): boolean => !!s?.notify;
export const MAX_MESSAGE = 1024;
const PLACEHOLDER = /\{\{\s*([^{}\s.]+)((?:\.[^{}\s.]+)*)\s*\}\}/g;

/** The input names a message refers to, sorted, once each. */
export function placeholders(message: string): string[] {
  return [...new Set([...message.matchAll(PLACEHOLDER)].map((m) => m[1]!))].sort();
}

/** Why a notify stage's message would be refused, or "". */
export function messageProblem(s: WorkflowStage): string {
  const message = s.notify?.message ?? "";
  const bytes = new TextEncoder().encode(message).length;
  if (bytes > MAX_MESSAGE) return `${bytes} bytes: keep it to ${MAX_MESSAGE}`;
  const stray = placeholders(message).filter((n) => !(n in s.inputs));
  return stray.length ? `${stray.map((n) => `{{${n}}}`).join(", ")} ${stray.length === 1 ? "names no input" : "name no inputs"} of this stage` : "";
}

export function suggestedNotifyId(w: Workflow): string {
  return unique("notify", taken(w));
}

/** Adds a notify stage; the first stage of a workflow reads the trigger
 * payload, as an agent's does. */
export function addNotify(w: Workflow, id: string, message = ""): Workflow {
  const next = addStage(w, id, "");
  next.stages[id]!.notify = { message };
  return next;
}

export const setMessage = (w: Workflow, id: string, message: string) => edit(w, (n) => void (stageOf(n, id).notify = { message: message.trim() ? message : "" }));

// ---- start stages ------------------------------------------------------------------

/** A start stage starts another workflow of the fleet instead of running an
 * agent, and may wait for it (internal/fleet/workflow_start.go). */
export const isStart = (s: WorkflowStage | undefined): boolean => !!s?.start;
/** It is done once the run it started has ended, and its result says how. */
export const waits = (s: WorkflowStage | undefined): boolean => !!s?.start?.wait;
/** How a run that a stage waited for may have ended: its result's `status`. */
export const ENDINGS = ["succeeded", "needs_attention", "failed", "stopped"];

export function suggestedStartId(w: Workflow): string {
  return unique("start", taken(w));
}

/** Adds a start stage: `workflow` is the one it starts, "" until it is chosen. */
export function addStart(w: Workflow, id: string, workflow = ""): Workflow {
  const next = addStage(w, id, "");
  next.stages[id]!.start = { workflow, wait: false };
  return next;
}

/** Sets which workflow a start stage starts. */
export function setStartWorkflow(w: Workflow, id: string, name: string): Workflow {
  if (!isStart(stageOf(w, id))) throw new EditError(`${id} starts no workflow`);
  return edit(w, (n) => void (n.stages[id]!.start!.workflow = name));
}

/** Sets whether a start stage waits for the run it starts. */
export function setStartWait(w: Workflow, id: string, wait: boolean): Workflow {
  if (!isStart(stageOf(w, id))) throw new EditError(`${id} starts no workflow`);
  const by = decisionAfter(w, id);
  if (!wait && by) throw new EditError(`${by} decides on how that run ended: remove it first`);
  return edit(w, (n) => void (n.stages[id]!.start!.wait = wait));
}

// ---- what a run returns --------------------------------------------------------------

/** Has a run's result hold `source`, a stage's result or the trigger payload,
 * under a name. Without any, the result is that of the stage that ends the run. */
export function addReturn(w: Workflow, source: string): Workflow {
  const base = sourceStage(source).stage || "event";
  return edit(w, (n) => void (n.returns[unique(base, (k) => Object.hasOwn(n.returns, k))] = source));
}
export function renameReturn(w: Workflow, from: string, to: string): Workflow {
  const name = to.trim();
  if (name === from) return w;
  if (!name) throw new EditError("Enter a name");
  if (Object.hasOwn(w.returns, name)) throw new EditError(`"${name}" is already returned`);
  return edit(w, (n) => void (n.returns = Object.fromEntries(Object.entries(n.returns).map(([k, src]) => [k === from ? name : k, src]))));
}
export const removeReturn = (w: Workflow, name: string) => edit(w, (n) => void delete n.returns[name]);

/** Names a workflow that is not saved yet; the stages that start it follow.
 * `last` is the name they had when the workflow's own could not be theirs: it
 * was cleared, or is that of one of the fleet's `workflows`, which they would
 * start instead. Pass what the call before returned. */
export function renameWorkflow(w: Workflow, name: string, workflows: string[], last = ""): { workflow: Workflow; last: string } {
  const own = (n: string) => !!n && !workflows.includes(n);
  const from = own(w.name.trim()) ? w.name.trim() : last;
  const to = name.trim();
  const workflow = edit(w, (n) => {
    n.name = name;
    if (own(from) && own(to)) for (const s of Object.values(n.stages)) if (s.start?.workflow === from) s.start.workflow = to;
  });
  return { workflow, last: from };
}

/** What a start stage may start: the fleet's workflows and the one being
 * edited, `name`, saved or not. `target`, what it starts now, stays listed when
 * the fleet does not have it. */
export function startOptions(workflows: string[], name: string, target: string): { value: string; label: string; disabled?: boolean }[] {
  const self = name.trim();
  const names = self && !workflows.includes(self) ? [...workflows, self] : workflows;
  return [
    ...(!target ? [{ value: "", label: "Choose a workflow…", disabled: true }] : names.includes(target) ? [] : [{ value: target, label: `${target} (missing)` }]),
    ...names.map((n) => ({ value: n, label: n === self ? `${n} (this workflow)` : n })),
  ];
}

/** What a case does: run a stage, finish the run, or go back a bounded number
 * of times. */
export type CaseAction = "to" | "finish" | "return";
export const actionOf = (c: WorkflowCase): CaseAction => (c.to ? "to" : c.returnTo ? "return" : "finish");

/** The decision on a stage's result. */
export const decisionAfter = (w: Workflow, stage: string): string | undefined => Object.keys(w.decisions).sort().find((d) => w.decisions[d]!.from === stage);

export interface Guard {
  decision: string;
  cases: string[];
}

/** The decisions whose cases lead to a stage, each with those cases: it runs
 * when one of them chooses it (fleet.Workflow.Guards). */
export function guardsOf(w: Workflow, stage: string): Guard[] {
  const out: Guard[] = [];
  for (const d of Object.keys(w.decisions).sort()) {
    const cases = Object.keys(w.decisions[d]!.cases).sort().filter((v) => w.decisions[d]!.cases[v]!.to === stage);
    if (cases.length) out.push({ decision: d, cases });
  }
  return out;
}

/** When a stage decisions lead to runs, in words. */
export const guardText = (guards: Guard[]): string => guards.map((g) => `${g.decision} is ${g.cases.join(" or ")}`).join(", or ");

/** A stage and everything it waits for, the stages that decide whether it runs
 * included. */
export function ancestors(w: Workflow, id: string): Set<string> {
  const out = new Set<string>();
  const visit = (s: string) => {
    if (out.has(s) || !w.stages[s]) return;
    out.add(s);
    for (const src of Object.values(w.stages[s].inputs)) {
      const { kind, stage } = sourceStage(src);
      if (kind === "stage") visit(stage);
    }
    for (const g of guardsOf(w, s)) visit(w.decisions[g.decision]!.from);
  };
  visit(id);
  return out;
}

/** Stages and decisions column by column, as the graph draws them: a stage is
 * right of what it reads, a decision right of its stage, and a stage a
 * decision leads to right of that decision. */
export function graphLevels(w: Workflow): string[][] {
  const depth = new Map<string, number>();
  const busy = new Set<string>();
  const of = (s: string): number => {
    const known = depth.get(s);
    if (known !== undefined) return known;
    if (busy.has(s)) return 0;
    busy.add(s);
    let d = 0;
    const dec = w.decisions[s];
    if (dec) {
      if (w.stages[dec.from]) d = of(dec.from) + 1;
    } else {
      for (const src of Object.values(w.stages[s]?.inputs ?? {})) {
        const { kind, stage } = sourceStage(src);
        if (kind === "stage" && w.stages[stage]) d = Math.max(d, of(stage) + 1);
      }
      for (const g of guardsOf(w, s)) d = Math.max(d, of(g.decision) + 1);
    }
    busy.delete(s);
    depth.set(s, d);
    return d;
  };
  const out: string[][] = [];
  for (const s of [...Object.keys(w.stages), ...Object.keys(w.decisions)].sort()) (out[of(s)] ??= []).push(s);
  return out.map((l) => l ?? []);
}

/** The stages level by level: a stage is one below the last one it reads. */
export function levels(w: Workflow): string[][] {
  return graphLevels(w)
    .map((l) => l.filter((id) => w.stages[id]))
    .filter((l) => l.length);
}

/** The stages that start with the run: they read no other stage's result. */
export const starts = (w: Workflow) => levels(w)[0] ?? [];

export const stageOrder = (w: Workflow) => levels(w).flat();

/** The stages that may read a stage's result. */
export function connectable(w: Workflow, from: string): string[] {
  const up = ancestors(w, from);
  return stageOrder(w).filter((s) => s !== w.entryStage && !up.has(s));
}

/** The stages a decision of `from` may loop back to; none from a stage
 * without an agent, as nothing decides on its result. */
export function returnTargets(w: Workflow, from: string): string[] {
  if (isAgentless(w.stages[from])) return [];
  const up = ancestors(w, from);
  return stageOrder(w).filter((s) => s !== from && up.has(s));
}

/** The stages a case of a decision may run: those after its stage. Other
 * decisions may lead to them too: they run when one of them chooses them. */
export function forwardTargets(w: Workflow, decision: string): string[] {
  const d = w.decisions[decision];
  if (!d) return [];
  const up = ancestors(w, d.from);
  return stageOrder(w).filter((s) => s !== w.entryStage && !up.has(s));
}

/** The stages a stage's way back may go to: itself or one before it; none from
 * a start stage. */
export function backTargets(w: Workflow, from: string): string[] {
  if (!w.stages[from] || isStart(w.stages[from])) return [];
  const up = ancestors(w, from);
  return stageOrder(w).filter((s) => up.has(s));
}

/** The stages a case of a decision may go back to: its stage or one before. */
export const decisionReturnTargets = (w: Workflow, decision: string): string[] => {
  const d = w.decisions[decision];
  if (!d) return [];
  const up = ancestors(w, d.from);
  return stageOrder(w).filter((s) => up.has(s));
};

const taken = (w: Workflow) => (x: string) => !!w.stages[x] || !!w.decisions[x];

export function suggestedStageId(w: Workflow, agent: string): string {
  let id = agent.replace(/[^A-Za-z0-9_-]/g, "_");
  if (!STAGE_ID.test(id)) id = `stage_${id}`;
  return unique(id, taken(w));
}

export function inputNameFor(s: WorkflowStage, source: string): string {
  return unique(source, (x) => x in s.inputs || x in s.returnInputs);
}

function unique(base: string, taken: (v: string) => boolean): string {
  if (!taken(base)) return base;
  for (let n = 2; ; n++) if (!taken(`${base}_${n}`)) return `${base}_${n}`;
}

export class EditError extends Error {}

const edit = (w: Workflow, fn: (w: Workflow) => void): Workflow => {
  const next = clone(w);
  fn(next);
  return next;
};

export function stageOf(w: Workflow, id: string): WorkflowStage {
  const s = w.stages[id];
  if (!s) throw new EditError(`stage ${id} no longer exists`);
  return s;
}

export function addStage(w: Workflow, id: string, agent: string): Workflow {
  if (!STAGE_ID.test(id)) throw new EditError("Use letters, digits, underscores or hyphens for the stage ID, starting with a letter or underscore");
  if (w.stages[id]) throw new EditError(`stage ${id} already exists`);
  if (w.decisions[id]) throw new EditError(`a decision is called ${id}`);
  return edit(w, (n) => {
    const first = Object.keys(n.stages).length === 0;
    n.stages[id] = newStage(agent);
    if (first) {
      n.entryStage = id;
      n.stages[id].inputs.event = PAYLOAD;
    }
  });
}

/** Lets `to` read the result of `from`, and reports the name it reads it
 * under; already reading it changes nothing. */
export function connect(w: Workflow, from: string, to: string): { workflow: Workflow; name: string; already: boolean } {
  if (!connectable(w, from).includes(to)) throw new EditError("Choose a downstream stage. Use a decision for a loop back.");
  const stage = stageOf(w, to);
  const have = Object.keys(stage.inputs).sort().find((k) => stage.inputs[k] === stageRef(from));
  if (have !== undefined) return { workflow: w, name: have, already: true };
  const name = inputNameFor(stage, from);
  return { workflow: bind(w, to, name, stageRef(from)), name, already: false };
}

/** Binds an input of a stage to a source. */
export function bind(w: Workflow, stage: string, name: string, source: string): Workflow {
  const s = stageOf(w, stage);
  const key = name.trim();
  if (!key) throw new EditError("Enter a name");
  if (key in s.inputs) throw new EditError(`input ${key} exists; unlink it to replace it`);
  if (key in s.returnInputs) throw new EditError(`return input ${key} already exists`);
  if (source.startsWith("previous.") && isAgentless(s)) throw new EditError(`${stage} ${isStart(s) ? "starts a workflow" : "notifies you"}, so it takes no feedback`);
  return edit(w, (n) => {
    const target = n.stages[stage]!;
    if (source.startsWith("previous.")) target.returnInputs[key] = source;
    else target.inputs[key] = source;
  });
}

export function renameInput(w: Workflow, stage: string, from: string, to: string): Workflow {
  const s = w.stages[stage]!;
  const key = to.trim();
  if (!key) throw new EditError("Enter a name");
  if (key === from) return w;
  if (key in s.inputs || key in s.returnInputs) throw new EditError(`"${key}" is already in use`);
  if (!(from in s.inputs) && !(from in s.returnInputs)) throw new EditError(`input "${from}" no longer exists`);
  return edit(w, (n) => {
    const t = n.stages[stage]!;
    const side = from in t.inputs ? t.inputs : t.returnInputs;
    side[key] = side[from]!;
    delete side[from];
    // A notify stage's message says the input by its name.
    if (t.notify) t.notify.message = t.notify.message.replace(PLACEHOLDER, (m, name: string, path: string) => (name === from ? `{{${key}${path}}}` : m));
  });
}

export function removeInput(w: Workflow, stage: string, name: string): Workflow {
  return edit(w, (n) => {
    delete n.stages[stage]!.inputs[name];
    delete n.stages[stage]!.returnInputs[name];
  });
}

/** Adds a rule, or changes the one for the value `was`. */
export function setRoute(w: Workflow, stage: string, field: string, value: string, route: Partial<WorkflowRoute>, was?: string): Workflow {
  const v = value.trim();
  if (!v) throw new EditError("Enter a value");
  if (route.returnTo && !(Number.isInteger(route.maxReturns) && route.maxReturns! > 0 && route.maxReturns! <= 2147483647)) throw new EditError("Maximum returns must be a positive integer");
  if (v !== was && Object.hasOwn(stageOf(w, stage).routes, v)) throw new EditError(`There is already a rule for "${v}"`);
  return edit(w, (n) => {
    const s = n.stages[stage]!;
    s.switchOn = field.trim() || "output.decision";
    if (was !== undefined && was !== v) delete s.routes[was];
    s.routes[v] = { finish: route.finish ?? "", returnTo: route.returnTo ?? "", maxReturns: route.maxReturns ?? 0, onLimit: route.onLimit ?? "" };
  });
}

export function removeRoute(w: Workflow, stage: string, value: string): Workflow {
  return edit(w, (n) => {
    const s = n.stages[stage]!;
    delete s.routes[value];
    if (!Object.keys(s.routes).length) s.switchOn = "";
  });
}

// ---- ways back ---------------------------------------------------------------------

/** How many times a new way back goes back, and what then. */
export const BACK_LIMIT = 3;
export const BACK_ON_LIMIT = ["needs_attention", "failed", "succeeded", "continue"] as const;

/** Why a stage that goes back every time cannot have a decision. */
export const backDecides = (stage: string, b: WorkflowBack) => `${stage} goes back to ${b.to} every time, so nothing would read a decision on its result: remove that way back first`;

/** What a way back does, in words. */
export function backText(from: string, b: WorkflowBack): string {
  const where = b.to === from ? "runs again" : `goes back to ${b.to}`;
  const then = b.onLimit === "continue" ? "then the run goes on" : `then the run ends ${b.onLimit.replace("_", " ")}`;
  return `${where} every time it is done, at most ${b.maxReturns}×, ${then}`;
}

/** Sends the run back from a stage to an earlier one, or itself, every time
 * it is done, with its result as feedback (fleet.WorkflowBack). A loop whose
 * stage a decision leads to ends when the decision chooses otherwise. */
export function setBack(w: Workflow, from: string, to: string, opts: { maxReturns?: number; onLimit?: string } = {}): Workflow {
  const s = stageOf(w, from);
  if (!w.stages[to]) throw new EditError(`stage ${to} no longer exists`);
  if (isStart(s)) throw new EditError(`${from} starts a workflow, so it has no way back`);
  if (!backTargets(w, from).includes(to)) throw new EditError(`${to} runs after ${from}: a way back goes to ${from} or a stage before it`);
  const decided = decisionAfter(w, from);
  if (decided) throw new EditError(`${from}'s result is decided by ${decided}: add a case that goes back instead`);
  if (Object.keys(s.routes).length) throw new EditError(`${from} has routes of its own: convert them to a decision`);
  const maxReturns = opts.maxReturns ?? s.back?.maxReturns ?? BACK_LIMIT;
  if (!(Number.isInteger(maxReturns) && maxReturns > 0 && maxReturns <= 2147483647)) throw new EditError("Maximum returns must be a positive integer");
  const onLimit = opts.onLimit ?? s.back?.onLimit ?? "needs_attention";
  if (!(BACK_ON_LIMIT as readonly string[]).includes(onLimit)) throw new EditError(`unknown outcome ${onLimit}`);
  const was = s.back?.to;
  let n = edit(w, (x) => void (x.stages[from]!.back = { to, maxReturns, onLimit }));
  // Moved elsewhere: the feedback it gave where it went before is no longer set.
  if (was && was !== to) for (const x of strayReturnInputs(n)) if (x.stage === was && n.stages[was]!.returnInputs[x.name] === previousRef(from)) n = removeInput(n, was, x.name);
  const target = n.stages[to]!;
  // A stage without an agent reads no feedback: it does the same each time.
  if (!isAgentless(target) && !Object.values(target.returnInputs).includes(previousRef(from))) n = bind(n, to, inputNameFor(target, from), previousRef(from));
  return n;
}

/** Takes a stage's way back away. The feedback it gave stays, to remove with
 * the unused feedback (strayReturnInputs). */
export const removeBack = (w: Workflow, from: string): Workflow => edit(w, (n) => void delete stageOf(n, from).back);

/** Removes a stage and everything that reads or returns to it, the decision
 * on its result and the cases that lead to it. */
export function removeStage(w: Workflow, id: string): Workflow {
  return edit(w, (n) => {
    delete n.stages[id];
    for (const s of Object.values(n.stages)) {
      for (const [k, src] of Object.entries(s.inputs)) if (src === stageRef(id)) delete s.inputs[k];
      for (const [k, src] of Object.entries(s.returnInputs)) if (src === previousRef(id)) delete s.returnInputs[k];
      for (const [v, r] of Object.entries(s.routes)) if (r.returnTo === id) delete s.routes[v];
      if (!Object.keys(s.routes).length) s.switchOn = "";
      if (s.back?.to === id) delete s.back;
    }
    for (const [d, dec] of Object.entries(n.decisions)) {
      if (dec.from === id) delete n.decisions[d];
      else for (const [v, c] of Object.entries(dec.cases)) if (c.to === id || c.returnTo === id) delete dec.cases[v];
    }
    for (const [k, src] of Object.entries(n.returns)) if (src === stageRef(id)) delete n.returns[k];
    if (n.entryStage === id) n.entryStage = stageOrder(n)[0] ?? "";
  });
}

export function renameStage(w: Workflow, from: string, to: string): Workflow {
  if (from === to) return w;
  if (!STAGE_ID.test(to)) throw new EditError("Use letters, digits, underscores or hyphens for the stage ID, starting with a letter or underscore");
  if (w.stages[to] || w.decisions[to]) throw new EditError(`${to} is already taken`);
  return edit(w, (n) => {
    const stages: Workflow["stages"] = {};
    for (const [id, s] of Object.entries(n.stages)) {
      for (const [k, src] of Object.entries(s.inputs)) if (src === stageRef(from)) s.inputs[k] = stageRef(to);
      for (const [k, src] of Object.entries(s.returnInputs)) if (src === previousRef(from)) s.returnInputs[k] = previousRef(to);
      for (const r of Object.values(s.routes)) if (r.returnTo === from) r.returnTo = to;
      if (s.back?.to === from) s.back.to = to;
      stages[id === from ? to : id] = s;
    }
    n.stages = stages;
    for (const d of Object.values(n.decisions)) {
      if (d.from === from) d.from = to;
      for (const c of Object.values(d.cases)) {
        if (c.to === from) c.to = to;
        if (c.returnTo === from) c.returnTo = to;
      }
    }
    for (const [k, src] of Object.entries(n.returns)) if (src === stageRef(from)) n.returns[k] = stageRef(to);
    if (n.entryStage === from) n.entryStage = to;
  });
}

export const setAgent = (w: Workflow, id: string, agent: string) => edit(w, (n) => void (n.stages[id]!.agent = agent));
export const setEntry = (w: Workflow, id: string) => edit(w, (n) => void (n.entryStage = id));
/** Sets a stage's own instructions. */
export const setPrompt = (w: Workflow, id: string, prompt: string) => edit(w, (n) => void (stageOf(n, id).prompt = prompt.trim() ? prompt : ""));

// ---- decisions -------------------------------------------------------------------

/** The field of a stage's result a decision reads: a name, or a dotted path. */
export const FIELD = /^[A-Za-z_][A-Za-z0-9_-]*(\.[A-Za-z_][A-Za-z0-9_-]*)*$/;
export const MAX_CASE_VALUE = 64;
export const MAX_MEANING = 1024;
export const MAX_PROMPT = 8192;
export const MAX_CASES = 16;

export function decisionOf(w: Workflow, id: string): WorkflowDecision {
  const d = w.decisions[id];
  if (!d) throw new EditError(`decision ${id} no longer exists`);
  return d;
}

/** Adds a decision on a stage's result, with no cases yet. */
export function addDecision(w: Workflow, from: string): { workflow: Workflow; id: string } {
  refuseDecision(w, from);
  const have = decisionAfter(w, from);
  if (have) throw new EditError(`${from}'s result is already decided by ${have}: add a case to it`);
  if (Object.keys(w.stages[from]!.routes).length) throw new EditError(`${from} has routes of its own: convert them to a decision`);
  if (w.stages[from]!.back) throw new EditError(backDecides(from, w.stages[from]!.back!));
  const id = unique("next_step", taken(w));
  return { workflow: edit(w, (n) => void (n.decisions[id] = { from, field: waits(n.stages[from]) ? "status" : "next_step", cases: {} })), id };
}

export function renameDecision(w: Workflow, from: string, to: string): Workflow {
  if (from === to) return w;
  if (!STAGE_ID.test(to)) throw new EditError("Use letters, digits, underscores or hyphens for the decision ID, starting with a letter or underscore");
  if (w.stages[to] || w.decisions[to]) throw new EditError(`${to} is already taken`);
  decisionOf(w, from);
  return edit(w, (n) => {
    n.decisions = Object.fromEntries(Object.entries(n.decisions).map(([id, d]) => [id === from ? to : id, d]));
  });
}

/** Moves a decision to another stage's result: cases that would run a stage
 * before it are kept but flagged by the daemon until they are changed. */
export function setDecisionFrom(w: Workflow, id: string, from: string): Workflow {
  refuseDecision(w, from);
  const other = decisionAfter(w, from);
  if (other && other !== id) throw new EditError(`${from}'s result is already decided by ${other}`);
  if (Object.keys(w.stages[from]!.routes).length) throw new EditError(`${from} has routes of its own: convert them to a decision`);
  if (w.stages[from]!.back) throw new EditError(backDecides(from, w.stages[from]!.back!));
  return edit(w, (n) => void (decisionOf(n, id).from = from));
}

export function setField(w: Workflow, id: string, field: string): Workflow {
  const f = field.trim().replace(/^output\./, "");
  if (!FIELD.test(f)) throw new EditError("Use a field name like next_step, or a path like triage.next_step");
  return edit(w, (n) => void (decisionOf(n, id).field = f));
}

/** Why a value cannot be a case, or "". */
export function caseValueProblem(d: WorkflowDecision, value: string, was?: string): string {
  if (!value.trim()) return "Enter the value the agent writes";
  if (value !== value.trim()) return "Remove the spaces around the value";
  if (new TextEncoder().encode(value).length > MAX_CASE_VALUE) return `Keep it to ${MAX_CASE_VALUE} bytes`;
  if (/\p{Cc}/u.test(value)) return "Use printable text";
  if (value !== was && Object.hasOwn(d.cases, value)) return `There is already a case "${value}"`;
  return "";
}

/** A case doing what `c` says, and nothing else. */
export function caseOf(c: Partial<WorkflowCase>): WorkflowCase {
  const meaning = c.meaning ?? "";
  if (c.to) return { meaning, to: c.to, finish: "", returnTo: "", maxReturns: 0, onLimit: "" };
  if (c.returnTo) return { meaning, to: "", finish: "", returnTo: c.returnTo, maxReturns: c.maxReturns ?? 2, onLimit: c.onLimit || "needs_attention" };
  return { meaning, to: "", finish: c.finish || "succeeded", returnTo: "", maxReturns: 0, onLimit: "" };
}

/** Adds a case, or changes the one called `was`. A case that runs a stage
 * gives that stage the deciding stage's result when it has none, so it can
 * act on it; one that goes back gives its stage the result as feedback when
 * `feedback` is set and the stage has an agent to read it. */
export function setCase(w: Workflow, id: string, value: string, c: Partial<WorkflowCase>, was?: string, feedback = false): Workflow {
  const d = decisionOf(w, id);
  const problem = caseValueProblem(d, value, was);
  if (problem) throw new EditError(problem);
  if (was === undefined && Object.keys(d.cases).length >= MAX_CASES) throw new EditError(`A decision has at most ${MAX_CASES} cases`);
  const next = caseOf(c);
  if (new TextEncoder().encode(next.meaning).length > MAX_MEANING) throw new EditError(`Keep the meaning to ${MAX_MEANING} bytes`);
  if (next.returnTo && !(Number.isInteger(next.maxReturns) && next.maxReturns > 0 && next.maxReturns <= 2147483647)) throw new EditError("Maximum returns must be a positive integer");
  if (next.to) {
    if (!w.stages[next.to]) throw new EditError(`stage ${next.to} no longer exists`);
    const changed = was === undefined || d.cases[was]?.to !== next.to;
    if (changed && !forwardTargets(w, id).includes(next.to)) throw new EditError(`${next.to} cannot follow this decision: choose a stage after ${d.from} that no other decision leads to, or go back to it instead`);
  }
  let n = edit(w, (x) => {
    const dec = x.decisions[id]!;
    if (was !== undefined && was !== value) {
      dec.cases = Object.fromEntries(Object.entries(dec.cases).map(([v, k]) => [v === was ? value : v, k]));
    }
    dec.cases[value] = next;
  });
  if (next.to) {
    const target = n.stages[next.to]!;
    if (!Object.values(target.inputs).includes(stageRef(d.from))) n = bind(n, next.to, inputNameFor(target, d.from), stageRef(d.from));
  }
  if (next.returnTo && feedback) {
    const target = n.stages[next.returnTo]!;
    if (!isAgentless(target) && !Object.values(target.returnInputs).includes(previousRef(d.from))) n = bind(n, next.returnTo, inputNameFor(target, d.from), previousRef(d.from));
  }
  return n;
}

export function removeCase(w: Workflow, id: string, value: string): Workflow {
  return edit(w, (n) => void delete decisionOf(n, id).cases[value]);
}

export function removeDecision(w: Workflow, id: string): Workflow {
  return edit(w, (n) => void delete n.decisions[id]);
}

/** Turns a stage's own switch_on routes into a decision node that does the
 * same: same field, values, finishes, returns and limits. */
export function convertRoutes(w: Workflow, stage: string): { workflow: Workflow; id: string } {
  const s = stageOf(w, stage);
  if (!Object.keys(s.routes).length) throw new EditError(`${stage} has no routes`);
  if (decisionAfter(w, stage)) throw new EditError(`${stage}'s result is already decided`);
  const id = unique("next_step", taken(w));
  const workflow = edit(w, (n) => {
    const st = n.stages[stage]!;
    n.decisions[id] = {
      from: stage,
      field: st.switchOn.replace(/^output\./, ""),
      cases: Object.fromEntries(Object.entries(st.routes).map(([v, r]) => [v, caseOf({ finish: r.finish, returnTo: r.returnTo, maxReturns: r.maxReturns, onLimit: r.onLimit })])),
    };
    st.switchOn = "";
    st.routes = {};
  });
  return { workflow, id };
}

/** What a case does, in words. */
export function caseText(d: WorkflowDecision, c: WorkflowCase): string {
  if (c.to) return `runs ${c.to}`;
  if (c.returnTo) return `${c.returnTo === d.from ? "runs it again" : `back to ${c.returnTo}`}, at most ${c.maxReturns}×, then ${c.onLimit.replace("_", " ")}`;
  return `ends the run: ${c.finish.replace("_", " ")}`;
}

/** Return inputs no return can set: of a stage nothing returns to any more,
 * or reading a stage that no return to it comes after. They make the
 * definition invalid. One that some returns set and others do not is fine:
 * a return hands back only what ran in its round (fleet.returnFeeds). */
export function strayReturnInputs(w: Workflow): { stage: string; name: string }[] {
  const before = new Map<string, Set<string>>();
  const add = (to: string, from: string) => {
    const set = before.get(to) ?? new Set<string>();
    for (const id of ancestors(w, from)) set.add(id);
    before.set(to, set);
  };
  for (const [id, s] of Object.entries(w.stages)) {
    for (const r of Object.values(s.routes)) if (r.returnTo) add(r.returnTo, id);
    if (s.back) add(s.back.to, id);
  }
  for (const d of Object.values(w.decisions)) for (const c of Object.values(d.cases)) if (c.returnTo) add(c.returnTo, d.from);
  return Object.entries(w.stages).flatMap(([stage, s]) =>
    Object.entries(s.returnInputs)
      .filter(([, src]) => !before.get(stage)?.has(sourceStage(src).stage))
      .map(([name]) => ({ stage, name })),
  );
}

export function same(a: Workflow, b: Workflow): boolean {
  return canonical(a) === canonical(b);
}

function canonical(w: Workflow): string {
  const sort = (v: unknown): unknown => (v && typeof v === "object" && !Array.isArray(v) ? Object.fromEntries(Object.entries(v).sort(([a], [b]) => (a < b ? -1 : 1)).map(([k, x]) => [k, sort(x)])) : v);
  return JSON.stringify(sort(w));
}

const route = (r: Partial<WorkflowRoute>): WorkflowRoute => ({ finish: r.finish ?? "", returnTo: r.returnTo ?? "", maxReturns: r.maxReturns ?? 0, onLimit: r.onLimit ?? "" });
const kase = (c: Partial<WorkflowCase>): WorkflowCase => ({ meaning: c.meaning ?? "", to: c.to ?? "", ...route(c) });

/** Fills in what a definition leaves out. */
export function normalize(w: Partial<Workflow>): Workflow {
  return {
    name: w.name ?? "",
    entryStage: w.entryStage ?? "",
    stages: Object.fromEntries(
      Object.entries(w.stages ?? {}).map(([id, s]) => [
        id,
        {
          agent: s.agent ?? "",
          prompt: s.prompt ?? "",
          inputs: s.inputs ?? {},
          returnInputs: s.returnInputs ?? {},
          switchOn: s.switchOn ?? "",
          routes: Object.fromEntries(Object.entries(s.routes ?? {}).map(([v, r]) => [v, route(r)])),
          ...(s.notify ? { notify: { message: s.notify.message ?? "" } } : {}),
          ...(s.start ? { start: { workflow: s.start.workflow ?? "", wait: s.start.wait ?? false } } : {}),
          ...(s.back ? { back: { to: s.back.to ?? "", maxReturns: s.back.maxReturns ?? 0, onLimit: s.back.onLimit ?? "" } } : {}),
        },
      ]),
    ),
    decisions: Object.fromEntries(
      Object.entries(w.decisions ?? {}).map(([id, d]) => [id, { from: d.from ?? "", field: d.field ?? "", cases: Object.fromEntries(Object.entries(d.cases ?? {}).map(([v, c]) => [v, kase(c)])) }]),
    ),
    instancePerStage: w.instancePerStage ?? false,
    memoryLimitGb: w.memoryLimitGb ?? 0,
    stageTimeoutMinutes: w.stageTimeoutMinutes ?? 0,
    returns: w.returns ?? {},
  };
}

// ---- runs --------------------------------------------------------------------------

interface RawStage {
  agent?: string;
  prompt?: string;
  inputs?: Record<string, string>;
  return_inputs?: Record<string, string>;
  switch_on?: string;
  routes?: Record<string, { finish?: string; return_to?: string; max_returns?: number; on_limit?: string }>;
  notify?: { message?: string };
  start?: { workflow?: string; wait?: boolean };
  back?: { to?: string; max_returns?: number; on_limit?: string };
}

export interface Visit {
  stage: string;
  /** Empty for a notify or start stage's. */
  agent: string;
  round: number;
  /** Empty for a notify or start stage's: it runs nowhere. */
  instance: string;
  status: "pending" | "creating" | "recovering" | "running" | "succeeded" | "failed" | "cancelled";
  started?: string;
  created?: string;
  launched?: string;
  finished?: string;
  inputs?: Record<string, unknown>;
  output?: unknown;
  decision?: string;
  error?: string;
  waiting?: string;
  released?: boolean;
  /** The visit's session group in the instance it shares with the run's
   * other visits; without one the instance is its own and it runs in "agent". */
  session?: string;
  /** Unanswered questions in this visit. The text stays in its terminal. */
  questions?: { id: string; pane: string }[];
  /** The run a start stage's visit waits for, or waited for. */
  started_run?: string;
}

export interface Run {
  id: string;
  fleet: string;
  workflow: string;
  trigger?: string;
  prompt?: string;
  /** "stopped" when someone stopped it (StopWorkflowRun). */
  status: "running" | Outcome | "stopped";
  started: string;
  finished?: string;
  round: number;
  trigger_payload?: unknown;
  definition: { name: string; entry_stage: string; stages: Record<string, RawStage>; decisions?: Record<string, RawDecision>; instance_per_stage?: boolean; memory_limit_gb?: number; stage_timeout_minutes?: number; returns?: Record<string, string> };
  current?: Record<string, number>;
  returns?: Record<string, number>;
  visits?: Visit[];
  failure?: string;
  result?: unknown;
  pending_inputs?: Record<string, string[]>;
  /** Stages a decision ruled out this round. */
  skipped?: string[];
  /** Its stages share one instance per deploy target. */
  shared_instance?: boolean;
  /** Workflow notifications, in order. */
  notifications?: RunNotification[];
  /** The start stage's visit that started it, in another run; unset for a run
   * that no run started. */
  started_by?: { run_id: string; workflow: string; stage: string; round: number };
}

/** The run a start stage's visit started, once it has; and how it ended, when
 * the stage waited for that. */
export interface StartedRun {
  workflow: string;
  run_id: string;
  status?: string;
  result?: unknown;
  failure?: string;
}
export function startedRun(r: Run, v: Visit): StartedRun | undefined {
  const o = v.output as Partial<StartedRun> | null | undefined;
  if (o?.workflow && o.run_id) return { ...o, workflow: o.workflow, run_id: o.run_id };
  const workflow = r.definition.stages[v.stage]?.start?.workflow;
  return workflow && v.started_run ? { workflow, run_id: v.started_run } : undefined;
}

export interface RunNotification {
  stage: string;
  round: number;
  message: string;
  at: string;
  question_id?: string;
}

/** The id the daemon gives a run's notification on Watch. */
export function notificationId(run: string, n: Pick<RunNotification, "stage" | "round" | "question_id">): string {
  const visit = `${run}/${n.stage}/${n.round}`;
  return n.question_id ? `${visit}/question/${n.question_id}` : visit;
}

/** The current visit of this stage that is waiting for an answer. */
export function askingVisit(r: Run, stage: string): Visit | undefined {
  const at = r.current?.[stage];
  const v = at === undefined ? undefined : r.visits?.[at];
  return r.status === "running" && v?.stage === stage && v.status === "running" && !v.finished && v.questions?.length ? v : undefined;
}

interface RawDecision {
  from: string;
  field: string;
  cases?: Record<string, { meaning?: string; to?: string; finish?: string; return_to?: string; max_returns?: number; on_limit?: string }>;
}

/** A run's definition, in the form the editor draws. */
export function runWorkflow(r: Run): Workflow {
  return normalize({
    name: r.definition.name,
    entryStage: r.definition.entry_stage,
    stages: Object.fromEntries(
      Object.entries(r.definition.stages ?? {}).map(([id, s]) => [
        id,
        {
          agent: s.agent ?? "",
          prompt: s.prompt ?? "",
          notify: s.notify && { message: s.notify.message ?? "" },
          start: s.start && { workflow: s.start.workflow ?? "", wait: !!s.start.wait },
          back: s.back && { to: s.back.to ?? "", maxReturns: s.back.max_returns ?? 0, onLimit: s.back.on_limit ?? "" },
          inputs: s.inputs ?? {},
          returnInputs: s.return_inputs ?? {},
          switchOn: s.switch_on ?? "",
          routes: Object.fromEntries(Object.entries(s.routes ?? {}).map(([v, x]) => [v, { finish: x.finish ?? "", returnTo: x.return_to ?? "", maxReturns: x.max_returns ?? 0, onLimit: x.on_limit ?? "" }])),
        },
      ]),
    ),
    decisions: Object.fromEntries(
      Object.entries(r.definition.decisions ?? {}).map(([id, d]) => [
        id,
        { from: d.from, field: d.field, cases: Object.fromEntries(Object.entries(d.cases ?? {}).map(([v, c]) => [v, kase({ meaning: c.meaning, to: c.to, finish: c.finish, returnTo: c.return_to, maxReturns: c.max_returns, onLimit: c.on_limit })])) },
      ]),
    ),
    instancePerStage: !!r.definition.instance_per_stage,
    memoryLimitGb: r.definition.memory_limit_gb ?? 0,
    stageTimeoutMinutes: r.definition.stage_timeout_minutes ?? 0,
    returns: r.definition.returns ?? {},
  });
}

/** The daemon's wait of a stage held back by its workflow's memory limit. */
export const MEMORY_WAIT = "waiting for memory";

/** Why a running run is held back by its workflow's memory limit, or "". */
export const memoryWait = (r: Run): string => (r.status === "running" ? (r.visits ?? []).find((v) => !v.finished && v.waiting?.startsWith(MEMORY_WAIT))?.waiting ?? "" : "");

/** The tmux session group a visit's agent runs in. */
export const visitSession = (v: Visit): string => v.session || "agent";

/** The case each decision took in a run's current round. */
export function decided(r: Run): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [id, d] of Object.entries(r.definition.decisions ?? {})) {
    const at = r.current?.[d.from];
    const v = at === undefined ? undefined : r.visits?.[at];
    if (v?.status === "succeeded" && v.decision) out[id] = v.decision;
  }
  return out;
}

/** The state a stage is drawn in. */
export function stageState(r: Run, stage: string): Visit["status"] | "waiting" | "skipped" | "" {
  const at = r.current?.[stage];
  if (at !== undefined) return r.visits?.[at]?.status ?? "";
  if (r.skipped?.includes(stage)) return "skipped";
  if (r.status === "running" && r.pending_inputs?.[stage]) return "waiting";
  return "";
}
