// Importing a workflow export: the workflow, the agents its stages run and
// the triggers that start it (internal/fleet/workflow_export.go). The daemon
// plans what the import does by default; the import dialog keeps what the
// user chose instead, says what is wrong with it, and sends it.
import type { Agent, Trigger, Workflow } from "../api/proto.gen";

export interface AgentChoice {
  use?: string;
  create?: string;
}

export interface TriggerChoice {
  add: boolean;
  name?: string;
  paused?: boolean;
}

/** One agent the file's stages run, as workflow.inspect plans it. */
export interface AgentPlan {
  /** Its name in the file: what its stages say. */
  name: string;
  /** The file's definition, as the fleet would add it; null when the file has none. */
  agent: Agent | null;
  stages: string[];
  /** The fleet's agent with this definition. */
  same: string;
  /** The fleet has an agent of this name. */
  named: boolean;
  /** What that agent has otherwise, when it is not the same. */
  differs: string[];
  choice: AgentChoice;
}

/** One of the file's triggers, as workflow.inspect plans it. */
export interface TriggerPlan {
  trigger: Trigger;
  /** The fleet's trigger that fires on what it fires on, with its prompt. */
  same: string;
  /** Another trigger of the fleet has its name. */
  taken: boolean;
  choice: TriggerChoice;
}

export interface ImportPlan {
  /** The file as it was read: the import sends it back. */
  text: string;
  workflow: Workflow;
  taken: boolean;
  agents: AgentPlan[];
  triggers: TriggerPlan[];
}

export interface ImportResult {
  workflow: string;
  replaced: boolean;
  agents: { name: string; as: string; added: boolean; differs?: string[] }[];
  triggers: { name: string; as?: string; added: boolean; paused?: boolean; same?: string; startsIt?: boolean; taken?: boolean }[];
}

/** The select value that adds the file's agent: agent names are trimmed, so none is this. */
export const ADD = " add";

/** Which agent runs the stages of one of the file's: one of the fleet's (by
 * name), or the file's, added (ADD) as `create`. "" until chosen. */
export interface AgentPick {
  run: string;
  create: string;
}

export type TriggerHow = "add" | "paused" | "skip";

export interface TriggerPick {
  how: TriggerHow;
  name: string;
}

export interface Picks {
  name: string;
  replace: boolean;
  agents: Record<string, AgentPick>;
  triggers: Record<string, TriggerPick>;
}

/** base, or base-2, base-3… : the first that `taken` does not have. */
export function freeName(base: string, taken: (n: string) => boolean): string {
  if (!taken(base)) return base;
  for (let i = 2; ; i++) if (!taken(`${base}-${i}`)) return `${base}-${i}`;
}

/** What the dialog starts with: the plan's choices. The fleet's names are
 * those it has now, for the names a new agent or trigger is offered. */
export function initialPicks(p: ImportPlan, agents: string[], triggers: string[]): Picks {
  const out: Picks = { name: p.workflow.name, replace: false, agents: {}, triggers: {} };
  for (const a of p.agents) {
    const create = freeName(a.name, (n) => agents.includes(n));
    out.agents[a.name] = { run: a.choice.use || (a.choice.create ? ADD : ""), create: a.choice.create || create };
  }
  for (const t of p.triggers) {
    const name = t.choice.name || t.trigger.name;
    out.triggers[t.trigger.name] = { how: !t.choice.add ? "skip" : t.choice.paused ? "paused" : "add", name: t.taken || triggers.includes(name) ? freeName(name, (n) => triggers.includes(n)) : name };
  }
  return out;
}

/** What the dialog says of one of the file's agents: how it compares with
 * the fleet's, then what the pick does with it. */
export function agentStatus(a: AgentPlan, k: AgentPick): string {
  const fact = !a.agent
    ? "The file does not define it."
    : a.same === a.name
      ? "You have this agent."
      : a.same
        ? `Your agent “${a.same}” is the same.`
        : a.named
          ? `Your agent of this name has another ${a.differs.join(" and ")}.`
          : "You don't have it.";
  const name = k.create.trim();
  const does =
    k.run === ADD
      ? name
        ? `The file's is added as “${name}”.`
        : "The file's is added."
      : !k.run
        ? "Choose one of your agents to run its stages."
        : k.run === a.same
          ? "It runs its stages."
          : k.run === a.name
            ? a.agent
              ? "Yours runs its stages, unless you add the file's under another name."
              : "Yours runs its stages."
            : `Your “${k.run}” runs its stages.`;
  return `${fact} ${does}`;
}

/** The fleet as the dialog checks the picks against it, as it is now. */
export interface Here {
  workflows: string[];
  agents: string[];
  triggers: string[];
  /** Names of the user's own new triggers, added in the same import. */
  pending: string[];
}

export interface Problems {
  name?: string;
  agents: Record<string, string>;
  triggers: Record<string, string>;
}

const count = (list: string[], v: string) => list.filter((x) => x === v).length;

/** What is wrong with the picks; nothing when the import may go. */
export function problems(p: ImportPlan, k: Picks, here: Here): Problems {
  const out: Problems = { agents: {}, triggers: {} };
  const name = k.name.trim();
  if (!name) out.name = "Give the workflow a name";
  else if (here.workflows.includes(name) && !k.replace) out.name = `This fleet has a workflow named "${name}": replace it, or choose another name`;
  const created = p.agents.flatMap((a) => (k.agents[a.name]?.run === ADD ? [k.agents[a.name]!.create.trim()] : []));
  for (const a of p.agents) {
    const pick = k.agents[a.name]!;
    if (pick.run === ADD) {
      const n = pick.create.trim();
      if (!a.agent) out.agents[a.name] = `The file does not define "${a.name}": choose one of your agents`;
      else if (!n) out.agents[a.name] = "Name the new agent";
      else if (here.agents.includes(n)) out.agents[a.name] = `You have an agent named "${n}": choose another name, or run its stages with yours`;
      else if (count(created, n) > 1) out.agents[a.name] = `Two new agents would be named "${n}"`;
    } else if (!pick.run) out.agents[a.name] = `Choose one of your agents to run ${a.stages.join(", ")}`;
    else if (!here.agents.includes(pick.run)) out.agents[a.name] = `Your agent "${pick.run}" no longer exists`;
  }
  const added = p.triggers.flatMap((t) => (k.triggers[t.trigger.name]?.how !== "skip" ? [k.triggers[t.trigger.name]!.name.trim()] : []));
  for (const t of p.triggers) {
    const pick = k.triggers[t.trigger.name]!;
    if (pick.how === "skip") continue;
    const n = pick.name.trim();
    if (!n) out.triggers[t.trigger.name] = "Name the trigger";
    else if (here.triggers.includes(n)) out.triggers[t.trigger.name] = `You have a trigger named "${n}": choose another name`;
    else if (count(added, n) > 1 || here.pending.includes(n)) out.triggers[t.trigger.name] = `Two triggers would be named "${n}"`;
  }
  return out;
}

export const ready = (x: Problems) => !x.name && !Object.keys(x.agents).length && !Object.keys(x.triggers).length;

/** The picks as workflow.import takes them. */
export function choices(p: ImportPlan, k: Picks) {
  const agents: Record<string, AgentChoice> = {};
  for (const a of p.agents) {
    const pick = k.agents[a.name]!;
    agents[a.name] = pick.run === ADD ? { create: pick.create.trim() } : { use: pick.run };
  }
  const triggers: Record<string, TriggerChoice> = {};
  for (const t of p.triggers) {
    const pick = k.triggers[t.trigger.name]!;
    triggers[t.trigger.name] = pick.how === "skip" ? { add: false } : { add: true, paused: pick.how === "paused", name: pick.name.trim() };
  }
  return { name: k.name.trim(), replace: k.replace, agents, triggers };
}

const list = (names: string[]) => names.join(", ");

/** What an import did, in a line. */
export function summary(r: ImportResult): string {
  const added = r.agents.filter((a) => a.added).map((a) => a.as);
  const used = r.agents.filter((a) => !a.added).map((a) => (a.as === a.name ? a.as : `${a.as} for ${a.name}`));
  const on = r.triggers.filter((t) => t.added).map((t) => `${t.as}${t.paused ? " (paused)" : ""}`);
  const off = r.triggers.filter((t) => !t.added).map((t) => t.name);
  const parts = [
    added.length && `added ${added.length === 1 ? "agent" : "agents"} ${list(added)}`,
    used.length && `used your ${used.length === 1 ? "agent" : "agents"} ${list(used)}`,
    on.length && `added ${on.length === 1 ? "trigger" : "triggers"} ${list(on)}`,
    off.length && `left out ${off.length === 1 ? "trigger" : "triggers"} ${list(off)}`,
  ].filter(Boolean);
  return `${r.replaced ? "Replaced" : "Imported"} ${r.workflow}${parts.length ? `: ${parts.join("; ")}` : ""}`;
}

/** The file name an export is offered under. */
export const exportFileName = (workflow: string) => `${workflow.trim().replace(/[^\w.-]+/g, "-").replace(/^[-.]+|-+$/g, "") || "workflow"}.fleet-workflow.yaml`;
