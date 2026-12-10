// Which triggers start a workflow, as its editor shows and changes them. The
// editor keeps its changes until the workflow is saved: they are saved with
// the definition in one write, or not at all, so a trigger never starts a
// workflow that is not stored, or a graph other than the one being saved.
import type { Trigger } from "../api/proto.gen";

/** One change the editor keeps: a stored trigger assigned to the workflow, as
 * it was when the user confirmed replacing what it starts; or a new trigger. */
export type TriggerLink = { attach: string; was: Trigger } | { create: Trigger };

export interface TriggerRow {
  name: string;
  /** The stored trigger, or the new one. */
  trigger: Trigger;
  /** Kept in the editor until the workflow is saved. */
  pending?: "attach" | "create";
  /** What an assigned trigger starts until then. */
  was?: string;
  /** Why the change can no longer be saved as it was confirmed. */
  problem?: string;
}

export const linkName = (l: TriggerLink) => ("attach" in l ? l.attach : l.create.name);

export const startsSame = (a: Pick<Trigger, "workflow" | "agentNames">, b: Pick<Trigger, "workflow" | "agentNames">) =>
  a.workflow === b.workflow && a.agentNames.length === b.agentNames.length && a.agentNames.every((n, i) => b.agentNames[i] === n);

const list = (names: string[]) => names.map((n) => `"${n}"`).join(names.length === 2 ? " and " : ", ");

/** What a trigger starts, in words. */
export function targetText(t: Pick<Trigger, "workflow" | "agentNames">): string {
  if (t.workflow) return `workflow "${t.workflow}"`;
  if (t.agentNames.length) return `${t.agentNames.length === 1 ? "agent" : "agents"} ${list(t.agentNames)}`;
  return "nothing";
}

/** Whether a stored trigger starts the workflow stored as name. */
const startsIt = (t: Trigger, name: string | undefined) => !!name && t.workflow === name && !t.agentNames.length;

/** The triggers that start the workflow: the stored ones, then the editor's
 * pending ones in the order they were added. stored is the workflow's saved
 * name; triggers are the fleet's, as they are now. */
export function triggerRows(triggers: Trigger[], stored: string | undefined, links: TriggerLink[]): TriggerRow[] {
  const rows: TriggerRow[] = triggers.filter((t) => startsIt(t, stored)).map((t) => ({ name: t.name, trigger: t }));
  for (const l of links) {
    if ("create" in l) {
      const taken = triggers.some((t) => t.name === l.create.name);
      rows.push({ name: l.create.name, trigger: l.create, pending: "create", problem: taken ? `A trigger named "${l.create.name}" was added elsewhere: rename this one` : undefined });
      continue;
    }
    const now = triggers.find((t) => t.name === l.attach);
    // Assigned meanwhile, by another editor: nothing is left to do.
    if (now && startsIt(now, stored)) continue;
    const problem = !now ? "Deleted elsewhere: it can no longer be assigned" : !startsSame(now, l.was) ? `Now starts ${targetText(now)}, not what you agreed to replace: remove it and assign it again` : undefined;
    rows.push({ name: l.attach, trigger: now ?? l.was, pending: "attach", was: targetText(l.was), problem });
  }
  return rows;
}

/** The fleet's triggers that may be assigned: those that start something else
 * and are not assigned here already. */
export function assignable(triggers: Trigger[], stored: string | undefined, links: TriggerLink[]): Trigger[] {
  const pending = new Set(links.map(linkName));
  return triggers.filter((t) => !startsIt(t, stored) && !pending.has(t.name));
}

/** What assigning a stored trigger to the workflow does, to confirm it. */
export function retargetText(t: Trigger, workflow: string, until = "you save the workflow"): string {
  const what = t.workflow ? `A trigger starts one workflow: assigned to ${workflow}, it no longer starts "${t.workflow}".` : `Assigned to ${workflow}, it starts that instead, and no longer starts ${t.agentNames.length === 1 ? "that agent" : "those agents"}.`;
  const kept = `Its ${t.type === "webhook" ? "webhook and filter" : t.type === "bash" ? "schedule and script" : "schedule"}, prompt${t.disabled ? ", paused state" : ", enabled state"} and name stay as they are.`;
  return `"${t.name}" starts ${targetText(t)}. ${what} ${kept} Nothing changes in the fleet until ${until}.`;
}

/** The links with l added: a trigger is linked once. */
export function addLink(links: TriggerLink[], l: TriggerLink): TriggerLink[] {
  return [...links.filter((x) => linkName(x) !== linkName(l)), l];
}

/** The links with the one of trigger name replaced by l, in its place. */
export function replaceLink(links: TriggerLink[], name: string, l: TriggerLink): TriggerLink[] {
  return links.map((x) => (linkName(x) === name ? l : x));
}

export const removeLink = (links: TriggerLink[], name: string) => links.filter((l) => linkName(l) !== name);

/** Why a new trigger cannot be kept beside the links: its name is pending
 * already. The daemon's own rules are checked by trigger.check. */
export function pendingClash(links: TriggerLink[], name: string, replacing?: string): string {
  const n = name.trim();
  return links.some((l) => linkName(l) === n && n !== replacing) ? `A trigger named "${n}" is already pending here` : "";
}

/** What the save sends for the links: an assigned trigger with what it
 * started when the user confirmed, so the bridge refuses if that changed. */
export const linksToSend = (links: TriggerLink[]) => links.map((l) => ("attach" in l ? { attach: l.attach, was: l.was } : { create: l.create }));
