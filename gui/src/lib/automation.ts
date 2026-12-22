import type { Agent, AutomationAgentStatus, FleetSettings, KubeClusterStatus, Trigger } from "../api/proto.gen";
import { targetLabel } from "./instance";

export const TRIGGER_TYPES = ["schedule", "webhook", "bash"] as const;

/** What names an agent: triggers, and workflow stages as `"workflow" stage id`. */
export function agentRefs(s: FleetSettings | undefined, agent: string): { triggers: string[]; stages: string[] } {
  return {
    triggers: (s?.triggers ?? []).filter((t) => t.agentNames.includes(agent)).map((t) => t.name),
    stages: (s?.workflows ?? []).flatMap((w) => Object.entries(w.stages).filter(([, st]) => st.agent === agent).map(([id]) => `"${w.name}" stage ${id}`)),
  };
}

export const workflowRefs = (s: FleetSettings | undefined, workflow: string) => (s?.triggers ?? []).filter((t) => t.workflow === workflow).map((t) => t.name);

/** The stages of other workflows that start a workflow, as `"workflow" stage id`. */
export const startedBy = (s: FleetSettings | undefined, workflow: string) =>
  (s?.workflows ?? []).filter((w) => w.name !== workflow).flatMap((w) => Object.keys(w.stages).sort().filter((id) => w.stages[id]!.start?.workflow === workflow).map((id) => `"${w.name}" stage ${id}`));

export function triggerSummary(t: Trigger): string {
  switch (t.type || "schedule") {
    case "schedule":
      return t.cron || "(no schedule)";
    case "bash":
      return `bash ${t.cron || "(no schedule)"}`;
    case "webhook":
      return `webhook:${t.webhookName}`;
  }
  return t.type;
}

export function agentTarget(a: Agent, clusters: KubeClusterStatus[] | undefined): { label: string; missing: boolean } {
  const missing = a.backend === "BACKEND_TYPE_KUBERNETES" && !!a.kubeCluster && !!clusters && !clusters.some((c) => c.cluster?.id === a.kubeCluster);
  return { label: targetLabel(a, clusters), missing };
}

export const agentStatus = (list: AutomationAgentStatus[], fleet: string, agent: string) => list.find((a) => a.fleet === fleet && a.agent === agent);

const FIELDS = [
  { name: "minute", lo: 0, hi: 59 },
  { name: "hour", lo: 0, hi: 23 },
  { name: "day", lo: 1, hi: 31 },
  { name: "month", lo: 1, hi: 12 },
  { name: "weekday", lo: 0, hi: 7 },
];

function expand(text: string, lo: number, hi: number): Set<number> | undefined {
  const out = new Set<number>();
  for (const part of text.split(",")) {
    const m = /^(\*|\d+)(?:-(\d+))?(?:\/(\d+))?$/.exec(part);
    if (!m) return undefined;
    const step = m[3] ? Number(m[3]) : 1;
    if (step < 1) return undefined;
    const from = m[1] === "*" ? lo : Number(m[1]);
    const to = m[1] === "*" ? hi : m[2] ? Number(m[2]) : m[3] ? hi : from;
    if (from < lo || to > hi || from > to) return undefined;
    for (let v = from; v <= to; v += step) out.add(v);
  }
  return out;
}

/** The next times a schedule fires, in this machine's time zone; undefined
 * when it is not one (the daemon says what is wrong with it). */
export function nextFires(cron: string, count: number, from = new Date()): Date[] | undefined {
  const parts = cron.trim().split(/\s+/);
  if (parts.length !== 5) return undefined;
  const sets = parts.map((p, i) => expand(p, FIELDS[i]!.lo, FIELDS[i]!.hi));
  if (sets.some((s) => !s)) return undefined;
  const [min, hour, dom, month, dow] = sets as Set<number>[];
  if (dow!.has(7)) dow!.add(0);
  const anyDom = parts[2] === "*";
  const anyDow = parts[4] === "*";
  const day = (d: Date) => {
    if (!month!.has(d.getMonth() + 1)) return false;
    const a = dom!.has(d.getDate());
    const b = dow!.has(d.getDay());
    return anyDom && anyDow ? true : anyDom ? b : anyDow ? a : a || b;
  };
  const out: Date[] = [];
  const at = new Date(from.getFullYear(), from.getMonth(), from.getDate());
  for (let i = 0; i < 366 * 5 && out.length < count; i++, at.setDate(at.getDate() + 1)) {
    if (!day(at)) continue;
    for (const h of [...hour!].sort((a, b) => a - b)) {
      for (const m of [...min!].sort((a, b) => a - b)) {
        const t = new Date(at.getFullYear(), at.getMonth(), at.getDate(), h, m);
        if (t > from && t.getHours() === h && out.length < count) out.push(t);
      }
    }
  }
  return out;
}

export interface TriggerEvent {
  name: string;
  at: string;
  head: string[];
  payload: string;
  outcomes: string[];
}

/** Splits a trigger's log into its events, newest first. */
export function parseEvents(logs: string): TriggerEvent[] {
  const out: TriggerEvent[] = [];
  let cur: TriggerEvent | undefined;
  let body: string[] = [];
  const done = () => {
    if (!cur) return;
    cur.payload = body.join("\n").trim();
    out.push(cur);
  };
  let inHead = false;
  for (const line of logs.split("\n")) {
    const start = /^===== event-(.*)\.log =====$/.exec(line);
    if (start) {
      done();
      cur = { name: start[1]!, at: "", head: [], payload: "", outcomes: [] };
      body = [];
      inHead = true;
      continue;
    }
    if (!cur) continue;
    const outcome = /^# outcome:\s*(.*)$/.exec(line);
    if (outcome) {
      cur.outcomes.push(outcome[1]!);
      continue;
    }
    if (inHead && line.startsWith("# ")) {
      const fired = /^# fired:\s*(.*)$/.exec(line);
      if (fired) cur.at = fired[1]!;
      cur.head.push(line.slice(2));
      continue;
    }
    inHead = false;
    body.push(line);
  }
  done();
  return out.reverse();
}

/**
 * oneLineCommand puts a pasted agent command on the one line the field keeps.
 * A backslash-newline continuation joins its lines as the shell would, and
 * other line breaks become spaces. Flattened alone, a continuation would leave
 * `\ `, an escaped space, which the shell passes on as an argument of its own
 * (codex then stops with "unexpected argument ' '", exit 2). A backslash that
 * a backslash escapes is not a continuation.
 */
export function oneLineCommand(command: string): string {
  return command.replace(/(?<!\\)((?:\\\\)*)\\\r?\n/g, "$1").replace(/\r?\n/g, " ");
}
