// The workflow graph: what may connect to what, and where stages are drawn
// (internal/tui/workflow_controls.go, workflow_graph.go). The daemon checks
// the whole definition; these rules keep the editor from offering what it
// would refuse.
import type { Workflow, WorkflowRoute, WorkflowStage } from "../api/proto.gen";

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

export function emptyWorkflow(name = ""): Workflow {
  return { name, entryStage: "", stages: {} };
}

export function newStage(agent: string): WorkflowStage {
  return { agent, inputs: {}, returnInputs: {}, switchOn: "", routes: {} };
}

/** A stage and everything it waits for. */
export function ancestors(w: Workflow, id: string): Set<string> {
  const out = new Set<string>();
  const visit = (s: string) => {
    if (out.has(s) || !w.stages[s]) return;
    out.add(s);
    for (const src of Object.values(w.stages[s].inputs)) {
      const { kind, stage } = sourceStage(src);
      if (kind === "stage") visit(stage);
    }
  };
  visit(id);
  return out;
}

/** The stages level by level: a stage is one below the last one it reads. */
export function levels(w: Workflow): string[][] {
  const depth = new Map<string, number>();
  const busy = new Set<string>();
  const of = (s: string): number => {
    const known = depth.get(s);
    if (known !== undefined) return known;
    if (busy.has(s)) return 0;
    busy.add(s);
    let d = 0;
    for (const src of Object.values(w.stages[s]?.inputs ?? {})) {
      const { kind, stage } = sourceStage(src);
      if (kind === "stage" && w.stages[stage]) d = Math.max(d, of(stage) + 1);
    }
    busy.delete(s);
    depth.set(s, d);
    return d;
  };
  const out: string[][] = [];
  for (const s of Object.keys(w.stages).sort()) (out[of(s)] ??= []).push(s);
  return out.map((l) => l ?? []);
}

/** The stages that start with the run: they read no other stage's result. */
export const starts = (w: Workflow) => levels(w)[0] ?? [];

export const stageOrder = (w: Workflow) => levels(w).flat();

/** The stages that may read a stage's result. */
export function connectable(w: Workflow, from: string): string[] {
  const up = ancestors(w, from);
  return stageOrder(w).filter((s) => s !== w.entryStage && !up.has(s));
}

/** The stages a decision of `from` may loop back to. */
export function returnTargets(w: Workflow, from: string): string[] {
  const up = ancestors(w, from);
  return stageOrder(w).filter((s) => s !== from && up.has(s));
}

export function suggestedStageId(w: Workflow, agent: string): string {
  let id = agent.replace(/[^A-Za-z0-9_-]/g, "_");
  if (!STAGE_ID.test(id)) id = `stage_${id}`;
  return unique(id, (x) => !!w.stages[x]);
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

/** approve finishes the run, reject sends the result back for revision. */
export function reviewPreset(w: Workflow, stage: string, returnTo: string, maxReturns: number): Workflow {
  if (Object.keys(stageOf(w, stage).routes).length) throw new EditError("choose an earlier stage for this new decision");
  let n = setRoute(w, stage, "output.decision", "approve", { finish: "succeeded" });
  n = setRoute(n, stage, "output.decision", "reject", { returnTo, maxReturns, onLimit: "needs_attention" });
  const target = n.stages[returnTo]!;
  if (Object.values(target.returnInputs).includes(previousRef(stage))) return n;
  return bind(n, returnTo, inputNameFor(target, stage), previousRef(stage));
}

/** Removes a stage and everything that reads or returns to it. */
export function removeStage(w: Workflow, id: string): Workflow {
  return edit(w, (n) => {
    delete n.stages[id];
    for (const s of Object.values(n.stages)) {
      for (const [k, src] of Object.entries(s.inputs)) if (src === stageRef(id)) delete s.inputs[k];
      for (const [k, src] of Object.entries(s.returnInputs)) if (src === previousRef(id)) delete s.returnInputs[k];
      for (const [v, r] of Object.entries(s.routes)) if (r.returnTo === id) delete s.routes[v];
      if (!Object.keys(s.routes).length) s.switchOn = "";
    }
    if (n.entryStage === id) n.entryStage = stageOrder(n)[0] ?? "";
  });
}

export function renameStage(w: Workflow, from: string, to: string): Workflow {
  if (from === to) return w;
  if (!STAGE_ID.test(to)) throw new EditError("Use letters, digits, underscores or hyphens for the stage ID, starting with a letter or underscore");
  if (w.stages[to]) throw new EditError(`stage ${to} already exists`);
  return edit(w, (n) => {
    const stages: Workflow["stages"] = {};
    for (const [id, s] of Object.entries(n.stages)) {
      for (const [k, src] of Object.entries(s.inputs)) if (src === stageRef(from)) s.inputs[k] = stageRef(to);
      for (const [k, src] of Object.entries(s.returnInputs)) if (src === previousRef(from)) s.returnInputs[k] = previousRef(to);
      for (const r of Object.values(s.routes)) if (r.returnTo === from) r.returnTo = to;
      stages[id === from ? to : id] = s;
    }
    n.stages = stages;
    if (n.entryStage === from) n.entryStage = to;
  });
}

export const setAgent = (w: Workflow, id: string, agent: string) => edit(w, (n) => void (n.stages[id]!.agent = agent));
export const setEntry = (w: Workflow, id: string) => edit(w, (n) => void (n.entryStage = id));

/** Return inputs of stages no decision returns to any more: they make the
 * definition invalid. */
export function strayReturnInputs(w: Workflow): { stage: string; name: string }[] {
  const returned = new Set(Object.values(w.stages).flatMap((s) => Object.values(s.routes).map((r) => r.returnTo)));
  return Object.entries(w.stages).flatMap(([stage, s]) => (returned.has(stage) ? [] : Object.keys(s.returnInputs).map((name) => ({ stage, name }))));
}

export function same(a: Workflow, b: Workflow): boolean {
  return canonical(a) === canonical(b);
}

function canonical(w: Workflow): string {
  const sort = (v: unknown): unknown => (v && typeof v === "object" && !Array.isArray(v) ? Object.fromEntries(Object.entries(v).sort(([a], [b]) => (a < b ? -1 : 1)).map(([k, x]) => [k, sort(x)])) : v);
  return JSON.stringify(sort(w));
}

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
          inputs: s.inputs ?? {},
          returnInputs: s.returnInputs ?? {},
          switchOn: s.switchOn ?? "",
          routes: Object.fromEntries(Object.entries(s.routes ?? {}).map(([v, r]) => [v, { finish: r.finish ?? "", returnTo: r.returnTo ?? "", maxReturns: r.maxReturns ?? 0, onLimit: r.onLimit ?? "" }])),
        },
      ]),
    ),
  };
}

// ---- runs --------------------------------------------------------------------------

interface RawStage {
  agent: string;
  inputs?: Record<string, string>;
  return_inputs?: Record<string, string>;
  switch_on?: string;
  routes?: Record<string, { finish?: string; return_to?: string; max_returns?: number; on_limit?: string }>;
}

export interface Visit {
  stage: string;
  agent: string;
  round: number;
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
}

export interface Run {
  id: string;
  fleet: string;
  workflow: string;
  trigger?: string;
  prompt?: string;
  status: "running" | Outcome;
  started: string;
  finished?: string;
  round: number;
  trigger_payload?: unknown;
  definition: { name: string; entry_stage: string; stages: Record<string, RawStage> };
  current?: Record<string, number>;
  returns?: Record<string, number>;
  visits?: Visit[];
  failure?: string;
  result?: unknown;
  pending_inputs?: Record<string, string[]>;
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
          agent: s.agent,
          inputs: s.inputs ?? {},
          returnInputs: s.return_inputs ?? {},
          switchOn: s.switch_on ?? "",
          routes: Object.fromEntries(Object.entries(s.routes ?? {}).map(([v, x]) => [v, { finish: x.finish ?? "", returnTo: x.return_to ?? "", maxReturns: x.max_returns ?? 0, onLimit: x.on_limit ?? "" }])),
        },
      ]),
    ),
  });
}

/** The state a stage is drawn in. */
export function stageState(r: Run, stage: string): Visit["status"] | "waiting" | "" {
  const at = r.current?.[stage];
  if (at !== undefined) return r.visits?.[at]?.status ?? "";
  if (r.status === "running" && r.pending_inputs?.[stage]) return "waiting";
  return "";
}
