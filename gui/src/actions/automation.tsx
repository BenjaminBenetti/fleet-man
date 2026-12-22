// Actions on agents, triggers and workflows.
import { bridge, errorText } from "../api/client";
import type { Agent, MutationReply } from "../api/proto.gen";
import { agentRefs, agentStatus, startedBy, workflowRefs } from "../lib/automation";
import { targetLabel, withWarnings, isRunning, isFailed, type Ref } from "../lib/instance";
import { data, onSwitch } from "../store/data";
import { notify, ui } from "../store/ui";
import { confirm, type MenuItem } from "../ui/overlay";
import { Download, KeyRound, History, Pause, Play, ScrollText, Trash2 } from "lucide-react";
import { exportWorkflow } from "../dialogs/workflowFiles";
import { openAutomationItem, openRuns, openTriggerLogs, openWorkflow } from "../dock/open";
import { startRun } from "../panels/runs";
import { createInstance } from "./instances";
import { openGroup } from "./sessions";
import { groupOf } from "../lib/sessions";
import { ensureTmux } from "../term/tmux";

type Kind = "agent" | "trigger" | "workflow";

async function saved(p: Promise<unknown>, done: string, failed: string): Promise<boolean> {
  try {
    const r = (await p) as Partial<MutationReply> | null;
    const text = withWarnings(done, r?.warnings);
    if (text) notify(r?.warnings?.length ? "warning" : "success", text);
    return true;
  } catch (e) {
    notify("error", failed + errorText(e));
    return false;
  }
}

export async function deleteItem(fleet: string, kind: Kind, name: string): Promise<boolean> {
  const s = data().state?.fleets[fleet]?.settings;
  if (kind === "agent") {
    const { triggers, stages } = agentRefs(s, name);
    if (triggers[0]) return notify("warning", `Agent "${name}" is used by trigger "${triggers[0]}" — remove it there first`), false;
    if (stages[0]) return notify("warning", `Agent "${name}" is used by workflow ${stages[0]} — change it there first`), false;
  }
  if (kind === "workflow") {
    const t = workflowRefs(s, name)[0];
    if (t) return notify("warning", `Workflow "${name}" is used by trigger "${t}" — change it there first`), false;
    const by = startedBy(s, name)[0];
    if (by) return notify("warning", `Workflow "${name}" is started by workflow ${by} — change it there first`), false;
  }
  if (!(await confirm({ title: `Delete ${kind}`, body: `Remove ${kind} "${name}" from ${fleet}?`, confirm: "Delete", danger: true }))) return false;
  return saved(bridge().call(`${kind}.delete`, { fleet, name }), `Deleted ${kind} "${name}"`, "Delete failed: ");
}

export function setTriggerDisabled(fleet: string, name: string, disabled: boolean): Promise<boolean> {
  return saved(bridge().call("trigger.setDisabled", { fleet, name, disabled }), `${disabled ? "Disabled" : "Enabled"} trigger "${name}"`, "Toggle failed: ");
}

export function orderItems(fleet: string, kind: "agents" | "triggers" | "workflows", names: string[]): Promise<boolean> {
  return saved(bridge().call("automation.order", { fleet, kind, names }), "", "Could not reorder: ");
}

/** Lets a trigger start an agent too. */
export async function addAgentToTrigger(fleet: string, trigger: string, agent: string): Promise<boolean> {
  const s = data().state?.fleets[fleet]?.settings;
  const t = s?.triggers.find((x) => x.name === trigger);
  if (!t || t.agentNames.includes(agent)) return false;
  const names = (s?.agents ?? []).map((a) => a.name).filter((n) => t.agentNames.includes(n) || n === agent);
  return saved(bridge().call("trigger.save", { fleet, name: trigger, item: { ...t, agentNames: names, workflow: "" } }), `"${trigger}" starts "${agent}" too`, "Could not save: ");
}

export type List = "triggers" | "agents" | "workflows";

/** Workflow editors that add an agent in a dialog over themselves, by panel id. */
export const agentDialogs = new Map<string, { fleet: string; open: () => void }>();

/** Opens an item, or the form of a new one. A new agent of the fleet the
 * active workflow editor is of is added over that editor, which stays. */
export function editItem(fleet: string, list: List, name: string): void {
  const editor = agentDialogs.get(ui().activePanel ?? "");
  if (list === "workflows") openWorkflow(fleet, name, name ? undefined : "New workflow");
  else if (list === "agents" && !name && editor?.fleet === fleet) editor.open();
  else openAutomationItem(fleet, list === "agents" ? "agent" : "trigger", name);
}

export function itemMenu(fleet: string, list: List, name: string): MenuItem[] {
  const s = data().state?.fleets[fleet]?.settings;
  const t = list === "triggers" ? s?.triggers.find((x) => x.name === name) : undefined;
  const a = list === "agents" ? s?.agents.find((x) => x.name === name) : undefined;
  return [
    { label: list === "workflows" ? "Open the editor" : "Edit", hint: "e", run: () => editItem(fleet, list, name) },
    ...(t
      ? [
          { label: t.disabled ? "Enable" : "Pause", icon: t.disabled ? <Play size={14} /> : <Pause size={14} />, hint: "s", run: () => void setTriggerDisabled(fleet, name, !t.disabled) },
          { label: "Event logs", icon: <ScrollText size={14} />, hint: "L", run: () => openTriggerLogs(fleet, name) },
        ]
      : []),
    ...(a ? [{ label: "Log in", icon: <KeyRound size={14} />, hint: "L", disabled: !agentStatus(data().automation, fleet, name)?.login, run: () => void logIn(fleet, a) }] : []),
    ...(list === "workflows"
      ? [
          { label: "Run…", icon: <Play size={14} />, run: () => startRun(fleet, name) },
          { label: "Runs", icon: <History size={14} />, hint: "H", run: () => openRuns(fleet, name) },
          { label: "Export…", icon: <Download size={14} />, tip: "To a file, with the agents it runs and the triggers that start it", run: () => void exportWorkflow(fleet, name) },
        ]
      : []),
    { separator: true },
    { label: "Delete…", icon: <Trash2 size={14} />, hint: "d", danger: true, run: () => void deleteItem(fleet, kindOf(list), name) },
  ];
}

const kindOf = (list: List): Kind => (list === "agents" ? "agent" : list === "triggers" ? "trigger" : "workflow");

/** The TUI's keys on an automation row; false for keys that are not. */
export function itemKey(e: { key: string; ctrlKey: boolean; metaKey: boolean; altKey: boolean }, fleet: string, list: List, name: string): boolean {
  if (e.ctrlKey || e.metaKey || e.altKey) return false;
  const s = data().state?.fleets[fleet]?.settings;
  switch (e.key) {
    case "a":
      editItem(fleet, list, "");
      return true;
    case "e":
    case "Enter":
      editItem(fleet, list, name);
      return true;
    case "d":
    case "Delete":
      void deleteItem(fleet, kindOf(list), name);
      return true;
    case "s": {
      const t = list === "triggers" ? s?.triggers.find((x) => x.name === name) : undefined;
      if (t) void setTriggerDisabled(fleet, name, !t.disabled);
      return !!t;
    }
    case "L": {
      const a = list === "agents" ? s?.agents.find((x) => x.name === name) : undefined;
      if (a) void logIn(fleet, a);
      else if (list === "triggers") openTriggerLogs(fleet, name);
      return list !== "workflows";
    }
    case "H":
      if (list === "workflows") openRuns(fleet, name);
      return list === "workflows";
  }
  return false;
}

// ---- logging an agent's tool in --------------------------------------------------

interface Pending {
  ref: Ref;
  tool: string;
  name: string;
  since: number;
}

let pending: Pending | undefined;
onSwitch(() => {
  pending = undefined;
});

/** Opens the login of an agent's tool where the agent runs. */
export async function logIn(fleet: string, agent: Agent): Promise<void> {
  const st = data().automation.find((a) => a.fleet === fleet && a.agent === agent.name);
  if (!st?.login) return notify("info", `Agent "${agent.name}" needs no login where it runs`);
  const name = { claude: "Claude", codex: "Codex", auggie: "Auggie" }[st.loginTool];
  if (!name) return notify("warning", st.login);
  const f = data().state?.fleets[fleet];
  if (!f) return;
  const there = f.instances.find((i) => isRunning(i) && !i.automated && i.backend === agent.backend && (i.kubeCluster ?? "") === agent.kubeCluster);
  if (there) return openLogin({ fleet, instance: there.name }, st.loginTool, name);
  const base = `login-${st.loginTool}`;
  const taken = new Set(f.instances.map((i) => i.name));
  let inst = base;
  for (let n = 2; taken.has(inst); n++) inst = `${base}-${n}`;
  const label = targetLabel(agent, data().clusters);
  const ref = { fleet, instance: inst };
  pending = { ref, tool: st.loginTool, name, since: Date.now() };
  notify("info", `Creating ${inst} on ${label} to log in to ${name}; the login opens once it runs`);
  const ok = await createInstance(ref, { backend: agent.backend, cluster: agent.kubeCluster, branch: "", color: "", remote: f.remote, label });
  if (!ok && pending?.ref === ref) pending = undefined;
}

/** Opens the pending login once its instance runs. */
export function checkLogin(): void {
  const p = pending;
  if (!p) return;
  const i = data().state?.fleets[p.ref.fleet]?.instances.find((x) => x.name === p.ref.instance);
  if (Date.now() - p.since > 30 * 60_000) pending = undefined;
  else if (isRunning(i)) {
    pending = undefined;
    void openLogin(p.ref, p.tool, p.name);
  } else if (isFailed(i)) {
    pending = undefined;
    notify("error", `Could not log in: ${p.ref.instance} failed: ${i?.error ?? ""}`);
  }
}

async function openLogin(r: Ref, tool: string, name: string): Promise<void> {
  notify("info", `Opening ${name} in ${r.instance} to log in`);
  try {
    await ensureTmux(r);
    const { session } = await bridge().call<{ session: string }>("session.login", { ...r, tool });
    openGroup(r, groupOf(r.instance, session) ?? session, true);
  } catch (e) {
    notify("error", `Could not start the login session: ${errorText(e)}`);
  }
}
