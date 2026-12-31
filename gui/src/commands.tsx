// Everything the palette, the menus and the keyboard can do.
import { Activity, Anchor, AppWindow, Boxes, Bug, Columns2, FileText, FolderOpen, FolderTree, Info, Keyboard, LayoutDashboard, LayoutTemplate, Network, Palette, Plus, Puzzle, RefreshCw, RotateCw, Rows2, Save, Settings, SquareTerminal, Stethoscope, Trash2, Upload, Workflow, X, ZoomIn } from "lucide-react";
import type { ReactNode } from "react";
import { bridge } from "./api/client";
import { importWorkflow } from "./dialogs/workflowFiles";
import { mac } from "./api/host";
import { cycleGroups } from "./actions/sessions";
import { newInstance, newSession, refresh, toggleInstance, stopInstance, startInstance } from "./actions/instances";
import { dockApi, findPanel, kindOf, leave, popout, requestClose, switchLayout, type OpenOptions } from "./dock/dock";
import { currentLayout, pickLayout, removeLayout, renameLayout, saveLayoutAs, updateLayout } from "./actions/layouts";
import { openActivity, openApplication, openArmada, openAutomation, openDashboard, openExplorer, openFiles, openFleet, openInspector, openLocal, openLogs, openPorts, openSettings, openWorkflow } from "./dock/open";
import { newFleet } from "./dialogs/newFleet";
import { showKeys } from "./dialogs/keys";
import { importPlugins } from "./dialogs/sharePlugins";
import { pickTheme } from "./dialogs/themes";
import { displayName, isRunning, isStopped, type Ref } from "./lib/instance";
import { data, isRemote } from "./store/data";
import { notify, selectedRef, setPrefs, ui } from "./store/ui";
import { allThemes } from "./theme/current";
import { groupController } from "./term/group";
import { openFind, splitPane } from "./panels/group";
import { PAGES } from "./panels/settingsPages";
import { createPane } from "./plugin/agent";
import { paneCommands } from "./plugin/open";
import { confirm } from "./ui/overlay";

export interface Command {
  id: string;
  title: string;
  group: string;
  icon?: ReactNode;
  /** Its shortcut, as shown. */
  keys?: string;
  /** Opens the panel that the + of a tab bar offers. */
  panel?: (at: OpenOptions) => void;
  /** Extra words the palette finds it by. */
  words?: string;
  /** Acts on the instance or fleet the user is in; `everything` has it for all. */
  here?: boolean;
  danger?: boolean;
  run: () => void;
}

const M = mac ? "⌘" : "Ctrl+";
const MS = mac ? "⌘⇧" : "Ctrl+Shift+";

/** The instance the user is in: the active panel's, else the selected one. */
export function currentRef(): Ref | undefined {
  const p = ui().activePanel ? dockApi()?.getPanel(ui().activePanel!) : undefined;
  const x = p?.params as Record<string, string> | undefined;
  if (x?.["instance"] && x["fleet"] && p && kindOf(p) !== "inspector") return { fleet: x["fleet"], instance: x["instance"] };
  return selectedRef(ui().selection);
}

const controller = () => (ui().activeGroup ? groupController(ui().activeGroup!) : undefined);

export function currentFleet(): string | undefined {
  return currentRef()?.fleet ?? ui().selection?.fleet ?? Object.keys(data().state?.fleets ?? {}).sort()[0];
}

function zoomUi(step: number): void {
  const next = step === 0 ? 1 : Math.round(Math.max(0.6, Math.min(2, ui().prefs.uiScale + step)) * 100) / 100;
  setPrefs({ uiScale: next });
}

function zoomTerm(step: number): void {
  setPrefs({ termFontSize: step === 0 ? 13 : Math.max(7, Math.min(36, ui().prefs.termFontSize + step)) });
}

export async function restartDaemon(): Promise<void> {
  if (!(await confirm({ title: "Restart daemon", body: "Restart this machine's fleet daemon? Instances and sessions keep running.", confirm: "Restart" }))) return;
  notify("info", "Restarting the fleet daemon…");
  try {
    await bridge().call("daemon.restart");
    notify("success", "Fleet daemon restarted");
  } catch (e) {
    notify("error", `Restart failed: ${e instanceof Error ? e.message : String(e)}`);
  }
}

function showMessages(): void {
  openActivity();
}

export function commands(): Command[] {
  const c = controller();
  const r = currentRef();
  const inst = r ? data().state?.fleets[r.fleet]?.instances.find((i) => i.name === r.instance) : undefined;
  const fleet = currentFleet();
  const focused = c?.focused;
  const list: (Command | false | "" | undefined)[] = [
    { id: "explorer", title: "Explorer", group: "Panels", icon: <FolderTree size={14} />, keys: `${MS}X`, panel: openExplorer, run: openExplorer },
    { id: "dashboard", title: "Dashboard", group: "Panels", icon: <LayoutDashboard size={14} />, panel: openDashboard, run: openDashboard },
    { id: "inspector", title: "Inspector", group: "Panels", icon: <Info size={14} />, panel: openInspector, run: openInspector },
    { id: "application", title: "Application", group: "Panels", icon: <Boxes size={14} />, words: "app map containers docker compose kubernetes pods services logs", panel: openApplication, run: openApplication },
    { id: "files", title: "File browser", group: "Panels", icon: <FolderOpen size={14} />, words: "workspace folders files copy paste upload download", panel: openFiles, run: openFiles },
    { id: "activity", title: "Activity", group: "Panels", icon: <Activity size={14} />, panel: openActivity, words: "jobs messages log", run: openActivity },
    { id: "ports", title: "Port forwards", group: "Panels", icon: <Network size={14} />, panel: openPorts, run: openPorts },
    { id: "armada", title: "Armada", group: "Panels", icon: <Anchor size={14} />, panel: openArmada, words: "remote fleets switch", run: openArmada },
    { id: "settings", title: "Settings", group: "Panels", icon: <Settings size={14} />, keys: `${M},`, panel: (at) => openSettings(undefined, at), run: () => void openSettings() },
    ...paneCommands(),
    { id: "plugin.create", title: "Create pane…", group: "Plugins", icon: <Puzzle size={14} />, words: "plugin new custom panel agent", run: () => createPane() },
    { id: "plugin.import", title: "Import plugins…", group: "Plugins", icon: <Upload size={14} />, words: "pane share zip", run: () => void importPlugins() },
    ...PAGES.map(([id, title, Icon, words]) => ({ id: `settings.${id}`, title: `Settings: ${title}`, group: "Settings", words, icon: <Icon size={14} />, run: () => void openSettings(id) })),
    { id: "theme", title: "Choose a theme…", group: "Appearance", icon: <Palette size={14} />, keys: `${MS}T`, words: "color dark light", run: () => pickTheme() },
    ...allThemes().map((t) => ({ id: `theme.${t.id}`, title: `Theme: ${t.name}`, group: "Appearance", words: `${t.family} ${t.description}`, run: () => setPrefs({ theme: t.id, followSystem: false }) })),
    { id: "zoom.in", title: "Interface: larger", group: "Appearance", icon: <ZoomIn size={14} />, keys: `${M}=`, run: () => zoomUi(0.1) },
    { id: "zoom.out", title: "Interface: smaller", group: "Appearance", keys: `${M}-`, run: () => zoomUi(-0.1) },
    { id: "zoom.reset", title: "Interface: usual size", group: "Appearance", keys: `${M}0`, run: () => zoomUi(0) },
    { id: "term.in", title: "Terminals: larger text", group: "Appearance", keys: `${MS}+`, run: () => zoomTerm(1) },
    { id: "term.out", title: "Terminals: smaller text", group: "Appearance", keys: `${MS}_`, run: () => zoomTerm(-1) },
    { id: "density", title: ui().prefs.density === "compact" ? "Comfortable density" : "Compact density", group: "Appearance", run: () => setPrefs({ density: ui().prefs.density === "compact" ? "comfortable" : "compact" }) },

    { id: "fleet.new", title: "New fleet…", group: "Fleets", icon: <Plus size={14} />, run: newFleet },
    fleet && { id: "instance.new", here: true, title: `New instance in ${fleet}…`, group: "Fleets", icon: <Plus size={14} />, keys: `${MS}N`, run: () => void newInstance(fleet) },
    fleet && { id: "fleet.settings", here: true, title: `${fleet}: settings`, group: "Fleets", run: () => void openFleet(fleet) },
    fleet && { id: "fleet.automation", here: true, title: `${fleet}: automation`, group: "Fleets", run: () => void openAutomation(fleet) },
    fleet && { id: "workflow.new", here: true, title: `${fleet}: new workflow`, group: "Fleets", icon: <Workflow size={14} />, run: () => void openWorkflow(fleet, "", "New workflow") },
    fleet && { id: "workflow.import", here: true, title: `${fleet}: import workflow…`, group: "Fleets", icon: <Upload size={14} />, words: "agents triggers yaml file", run: () => void importWorkflow(fleet) },
    { id: "refresh", title: "Refresh", group: "Fleets", icon: <RefreshCw size={14} />, keys: "F5", run: () => void refresh() },
    { id: "start.all", title: "Start every stopped instance", group: "Fleets", run: () => each(isStopped, (x) => void startInstance(x)) },
    { id: "stop.all", title: "Stop every running instance…", group: "Fleets", run: () => void confirm({ title: "Stop all", body: "Stop every running instance of every fleet?", confirm: "Stop" }).then((ok) => ok && each(isRunning, (x) => void stopInstance(x))) },

    r && inst && { id: "session.new", here: true, title: `${displayName(inst)}: new session…`, group: "Sessions", icon: <SquareTerminal size={14} />, keys: `${MS}S`, run: () => newSession(r) },
    r && inst && { id: "instance.logs", here: true, title: `${displayName(inst)}: logs`, group: "Sessions", icon: <FileText size={14} />, run: () => void openLogs(r) },
    r && inst && { id: "instance.toggle", here: true, title: `${displayName(inst)}: ${isRunning(inst) ? "stop" : "start"}`, group: "Sessions", run: () => toggleInstance(r) },
    c && focused && { id: "pane.right", title: "Split pane right", group: "Sessions", icon: <Columns2 size={14} />, keys: `${MS}D`, run: () => void splitPane(c, focused, "right") },
    c && focused && { id: "pane.down", title: "Split pane down", group: "Sessions", icon: <Rows2 size={14} />, keys: `${MS}E`, run: () => void splitPane(c, focused, "bottom") },
    c && focused && { id: "pane.zoom", title: "Zoom pane", group: "Sessions", keys: `${MS}Enter`, run: () => c.zoom(focused) },
    c && { id: "pane.balance", title: "Balance panes", group: "Sessions", run: () => c.balance() },
    c && { id: "pane.next", title: "Next pane", group: "Sessions", keys: `${MS}]`, run: () => c.focusNext(1) },
    c && { id: "pane.prev", title: "Previous pane", group: "Sessions", keys: `${MS}[`, run: () => c.focusNext(-1) },
    c && focused && { id: "pane.kill", title: "End this pane's session", group: "Sessions", icon: <Trash2 size={14} />, run: () => void c.kill(focused) },
    c && focused && { id: "pane.find", title: "Find in terminal", group: "Sessions", keys: `${MS}F`, run: () => { const t = c.terminals.get(focused); if (t) openFind(t); } },
    r && { id: "group.next", title: "Next session of the instance", group: "Sessions", keys: "Ctrl+PgDn", run: () => cycleGroups(r, c?.group ?? "", 1) },
    r && { id: "group.prev", title: "Previous session of the instance", group: "Sessions", keys: "Ctrl+PgUp", run: () => cycleGroups(r, c?.group ?? "", -1) },

    { id: "panel.popout", title: "Move panel to a window", group: "Layout", icon: <AppWindow size={14} />, keys: `${MS}O`, run: () => withPanel((p) => void popout(p)) },
    { id: "panel.max", title: "Maximize or restore panel", group: "Layout", keys: `${MS}M`, run: () => withPanel((p) => (p.api.isMaximized() ? p.api.exitMaximized() : p.api.maximize())) },
    { id: "panel.close", title: "Close panel", group: "Layout", icon: <X size={14} />, keys: `${MS}W`, run: () => withPanel((p) => void requestClose(p.id)) },
    { id: "layout.save", title: "Save layout…", group: "Layout", icon: <Save size={14} />, run: () => void saveLayoutAs() },
    currentLayout() && { id: "layout.update", title: `Update layout ${currentLayout()} with the panels open now`, group: "Layout", icon: <Save size={14} />, run: () => void updateLayout(currentLayout()) },
    { id: "layout.default", title: "Restore the default layout", group: "Layout", icon: <LayoutTemplate size={14} />, run: () => void switchLayout("default") },
    { id: "layout.manage", title: "Manage layouts…", group: "Layout", words: "window layouts rename reorder", icon: <LayoutTemplate size={14} />, run: () => void openSettings("layouts") },
    ...ui().prefs.layouts.map((l) => ({ id: `layout.${l.name}`, title: `Layout: ${l.name}`, group: "Layout", run: () => void switchLayout(l) })),
    ui().prefs.layouts.length > 0 && { id: "layout.rename", title: "Rename a saved layout…", group: "Layout", run: () => void pickLayout("Rename layout", renameLayout) },
    ui().prefs.layouts.length > 0 && { id: "layout.delete", title: "Delete a saved layout…", group: "Layout", run: () => void pickLayout("Delete layout", removeLayout) },

    { id: "keys", title: "Keyboard shortcuts", group: "Help", icon: <Keyboard size={14} />, keys: `${M}/`, run: showKeys },
    { id: "messages", title: "Message history", group: "Help", run: showMessages },
    { id: "doctor", title: "Run fleet doctor", group: "Help", icon: <Stethoscope size={14} />, run: () => void openLocal("doctor", "Doctor") },
    !isRemote() && { id: "daemon.logs", title: "Daemon logs", group: "Help", icon: <FileText size={14} />, run: () => void openLocal("daemon-log", "Daemon logs", "all") },
    !isRemote() && { id: "daemon.restart", title: "Restart daemon", group: "Help", icon: <RotateCw size={14} />, run: () => void restartDaemon() },
    { id: "reload", title: "Reload the window", group: "Help", icon: <Bug size={14} />, run: () => void leave(() => window.location.reload()) },
    { id: "quit", title: "Quit", group: "Help", run: () => void leave(() => void bridge().call("app.quit")) },
  ];
  return list.filter((x): x is Command => !!x);
}

function each(match: (i: never) => boolean, fn: (r: Ref) => void): void {
  for (const f of Object.values(data().state?.fleets ?? {})) for (const i of f.instances) if (match(i as never)) fn({ fleet: f.name, instance: i.name });
}

function withPanel(fn: (p: NonNullable<ReturnType<typeof findPanel>>) => void): void {
  const p = ui().activePanel ? dockApi()?.getPanel(ui().activePanel!) : undefined;
  if (p) fn(p);
}
