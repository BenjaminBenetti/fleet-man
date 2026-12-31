// Opens each kind of panel with its title.
import type { ShellTarget } from "../application/model";
import { refKey, type Ref } from "../lib/instance";
import { rpc } from "../api/client";
import { data } from "../store/data";
import { openPanel, panelId, type ActivityTab, type OpenOptions } from "./dock";

let n = Date.now() % 100000;

export const openExplorer = (o?: OpenOptions) => openPanel("explorer", {}, "Explorer", o);
export const openDashboard = (o?: OpenOptions) => openPanel("dashboard", {}, "Dashboard", o);
export const openInspector = (o?: OpenOptions) => openPanel("inspector", {}, "Inspector", o);
export const openApplication = (o?: OpenOptions) => openPanel("application", {}, "Application", o);
export const openFiles = (o?: OpenOptions) => openPanel("files", {}, "File browser", o);
/** One-shot selection in the active instance's workspace. */
export const openWorkspaceFile = (r: Ref, path: string) =>
  openPanel("files", { preview: { key: refKey(r), path } }, "File browser");
export const openFilePreview = () => openPanel("filePreview", {}, "File preview");
/** Opens the Activity panel; on its tab `tab`, when given. */
export const openActivity = (o?: OpenOptions, tab?: ActivityTab) => openPanel("activity", tab ? { tab, at: ++n } : {}, "Activity", o);
export const openPorts = (o?: OpenOptions) => openPanel("ports", {}, "Port forwards", o);
export const openArmada = (o?: OpenOptions) => openPanel("armada", {}, "Armada", o);
export const openSettings = (section?: string, o?: OpenOptions) => openPanel("settings", { section }, "Settings", o);
export const openFleet = (fleet: string, section?: string) => openPanel("fleet", { fleet, section }, `${fleet} settings`);
export const openAutomation = (fleet: string, o?: OpenOptions) => openPanel("automation", { fleet }, `${fleet} automation`, o);

/** Opens a fleet's automation board with one of its items in the form. */
export function openAutomationItem(fleet: string, kind: "trigger" | "agent", name: string): void {
  openPanel("automation", { fleet, pick: { kind, name, at: ++n } }, `${fleet} automation`);
}

export const openWorkflow = (fleet: string, name: string, draft?: string) => openPanel("workflow", { fleet, name, draft }, name || draft || "Workflow");
export const openRuns = (fleet: string, workflow: string, run?: string) => openPanel("runs", { fleet, workflow, run, at: run ? ++n : undefined }, `${workflow || fleet} runs`);
export const openLogs = (r: Ref, o?: OpenOptions) => openPanel("logs", { fleet: r.fleet, instance: r.instance }, `${r.instance} logs`, o);
export const openTriggerLogs = (fleet: string, trigger: string) => openPanel("triggerLogs", { fleet, trigger }, `${trigger} events`);
export const openShell = (r: Ref, o?: OpenOptions, target?: { name: string; shell?: ShellTarget; endpoint: string; containerId?: string }) =>
  openPanel("shell", {
    fleet: r.fleet, instance: r.instance, n: ++n,
    ...(target && { application: target.shell, applicationTarget: { endpoint: target.endpoint, containerId: target.containerId } }),
  }, target?.shell ? `${target.name} · ${r.instance}` : `${r.instance} shell`, o);
/** Opens VS Code on the instance in a panel of its own, beside any it has. */
export const openEditorPanel = (r: Ref, o?: OpenOptions) => openPanel("editor", { fleet: r.fleet, instance: r.instance, n: ++n }, `${r.instance} VS Code`, o);

/** Opens the terminal with this outstanding question, or its run if it ended. */
export async function openQuestion(fleet: string, workflow: string, runId: string, stage: string, round: number, questionId: string): Promise<void> {
  const gen = data().conn?.gen;
  try {
    const target = await rpc("ResolveWorkflowQuestion", { fleet, runId, stage, round, questionId });
    if (data().conn?.gen !== gen) return;
    if (target.instance && target.session && target.pane && target.containerId) {
      openPanel("shell", { fleet, instance: target.instance, question: { ...target, questionId, runId, workflow, stage, round }, n: ++n }, `${stage} · ${target.instance}`);
      return;
    }
  } catch {
    // The visit ended, or this daemon cannot resolve an exact terminal.
  }
  if (data().conn?.gen === gen) openRuns(fleet, workflow, runId);
}
/** What to do once a local command ended, by its panel. */
export const localDone = new Map<string, (code: number) => void>();

export function openLocal(kind: string, title: string, arg?: string, done?: (code: number) => void): void {
  const params = { kind, arg, title, n: ++n };
  if (done) localDone.set(panelId("local", params), done);
  openPanel("local", params, title);
}
