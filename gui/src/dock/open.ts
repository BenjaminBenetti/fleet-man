// Opens each kind of panel with its title.
import type { Ref } from "../lib/instance";
import { openPanel, panelId, type ActivityTab, type OpenOptions } from "./dock";

let n = Date.now() % 100000;

export const openExplorer = (o?: OpenOptions) => openPanel("explorer", {}, "Explorer", o);
export const openDashboard = (o?: OpenOptions) => openPanel("dashboard", {}, "Dashboard", o);
export const openInspector = (o?: OpenOptions) => openPanel("inspector", {}, "Inspector", o);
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
export const openShell = (r: Ref, o?: OpenOptions) => openPanel("shell", { fleet: r.fleet, instance: r.instance, n: ++n }, `${r.instance} shell`, o);
/** What to do once a local command ended, by its panel. */
export const localDone = new Map<string, (code: number) => void>();

export function openLocal(kind: string, title: string, arg?: string, done?: (code: number) => void): void {
  const params = { kind, arg, title, n: ++n };
  if (done) localDone.set(panelId("local", params), done);
  openPanel("local", params, title);
}
