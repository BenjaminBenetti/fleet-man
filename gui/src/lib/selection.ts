// What is selected, which is also the instance or fleet the user is at. There is
// one, whichever panel they are in: a panel of one instance or fleet makes it
// its own when the user goes into it.
import type { Ref } from "./instance";

/** A selected row of the explorer. */
export type Selection =
  | { kind: "fleet"; fleet: string }
  | { kind: "instance"; fleet: string; instance: string }
  | { kind: "session"; fleet: string; instance: string; group: string }
  | { kind: "desktop"; fleet: string; instance: string; desktop: string }
  | { kind: "new-session"; fleet: string; instance: string }
  | { kind: "automation"; fleet: string; list: "triggers" | "agents" | "workflows"; name?: string };

export function selectedRef(s: Selection | undefined): Ref | undefined {
  return s && "instance" in s ? { fleet: s.fleet, instance: s.instance } : undefined;
}

export function rowKey(s: Selection): string {
  switch (s.kind) {
    case "fleet": return `f:${s.fleet}`;
    case "instance": return `i:${s.fleet}/${s.instance}`;
    case "session": return `s:${s.fleet}/${s.instance}/${s.group}`;
    case "desktop": return `d:${s.fleet}/${s.instance}/${s.desktop}`;
    case "new-session": return `n:${s.fleet}/${s.instance}`;
    case "automation": return `a:${s.fleet}/${s.list}/${s.name ?? ""}`;
  }
}

/** The row and those above it: its instance's and its fleet's. */
export function rowsUp(s: Selection): Selection[] {
  const r = selectedRef(s);
  const up: Selection[] = [...(r && s.kind !== "instance" ? [{ kind: "instance" as const, ...r }] : []), ...(s.kind !== "fleet" ? [{ kind: "fleet" as const, fleet: s.fleet }] : [])];
  return [s, ...up];
}

/** What a panel of this kind is about; undefined of one about everything. */
export function subjectOf(kind: string, params: Record<string, unknown>): Selection | undefined {
  const { fleet, instance, group, desktop } = params as Record<string, string | undefined>;
  if (!fleet) return undefined;
  if (!instance) return { kind: "fleet", fleet };
  if (kind === "desktop" && desktop) return { kind: "desktop", fleet, instance, desktop };
  return kind === "group" && group ? { kind: "session", fleet, instance, group } : { kind: "instance", fleet, instance };
}

/** What becomes selected once the user is at the subject; undefined to leave it
 * as it is: within the instance or fleet, the row they picked stays. */
export function followed(now: Selection | undefined, subject: Selection): Selection | undefined {
  const r = selectedRef(subject);
  if (!r) return now?.fleet === subject.fleet ? undefined : subject;
  const at = selectedRef(now);
  if (at?.fleet !== r.fleet || at.instance !== r.instance) return { kind: "instance", ...r };
  if ((subject.kind !== "session" && subject.kind !== "desktop") || now?.kind === "instance") return undefined;
  return now && rowKey(now) === rowKey(subject) ? undefined : subject;
}
