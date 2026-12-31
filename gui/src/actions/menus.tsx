// Context menus, and the keys that run the same actions (the TUI's).
import { editItem, itemKey } from "./automation";
import { Boxes, ClipboardCopy, Code2, Copy, ExternalLink, FileText, FolderInput, FolderOpen, Globe, GitPullRequest, Hammer, Monitor, Network, Palette, Pencil, Play, Plus, Rocket, Settings2, Square, SquareTerminal, Tag, Terminal, Trash2, Zap, Crosshair, Columns2, AppWindow, Upload } from "lucide-react";
import type { KeyboardEvent } from "react";
import { copyText, host } from "../api/host";
import type { DesktopSession, Fleet } from "../api/proto.gen";
import { openApplication, openAutomation, openFiles, openFleet, openWorkflow } from "../dock/open";
import { makeActive } from "../dock/active";
import { INSTANCE_COLORS, STATUS, colorVar, displayName, isBusy, isRunning, isStopped, parseRef, prTag, refKey, type Ref } from "../lib/instance";
import { groupLabel, type SessionGroup } from "../lib/sessions";
import { desktopLabel } from "../lib/desktops";
import { currentInstance, data, instanceIn } from "../store/data";
import { attempt, notify, setPrefs, ui, useUI, type Selection } from "../store/ui";
import { newFleet } from "../dialogs/newFleet";
import { importWorkflow } from "../dialogs/workflowFiles";
import { confirm, prompt, type MenuItem } from "../ui/overlay";
import { bridge } from "../api/client";
import {
  cloneInstance, copyIn, deleteFleet, deleteInstances, editInstance, needsRecovery, newInstance, newSession, openBrowser, openDesktopEditor, openEditor, openInstance, openPr, openTerminal, plainShell, portForward, quickSession, rebuildInstance, refresh,
  setColor, shipPr, showLogs, startInstance, stopInstance, tagInstance, toggleInstance,
} from "./instances";
import { deleteGroup, groupIsOpen, groupsOf, openSessionGroup, renameGroup } from "./sessions";
import { deleteDesktop, desktopPanel, desktopsOf, openDesktop, renameDesktop } from "./desktops";
import { closePanels, mainGroup, requestClose, type OpenOptions } from "../dock/dock";
import { paneItems } from "../plugin/open";
import { Dot } from "../ui/basic";

/** Instances an action applies to: the marked ones when it was asked on one of them. */
export function targetsOf(r: Ref): Ref[] {
  const marked = ui().marked;
  return marked.includes(refKey(r)) && marked.length > 1 ? marked.map(parseRef).filter((x) => currentInstance(x)) : [r];
}

const each = (refs: Ref[], fn: (r: Ref) => void) => () => refs.forEach(fn);

/** `refs` are the instances it acts on. */
export function instanceMenu(r: Ref, refs = targetsOf(r)): MenuItem[] {
  const i = instanceIn(data().state, r);
  if (!i) return [];
  if (refs.length > 1) {
    return [
      { heading: `${refs.length} instances` },
      { label: "Start", icon: <Play size={14} />, run: each(refs.filter((x) => isStopped(currentInstance(x))), (x) => void startInstance(x)) },
      { label: "Stop", icon: <Square size={14} />, run: each(refs.filter((x) => isRunning(currentInstance(x))), (x) => void stopInstance(x)) },
      { label: "Open shells", icon: <SquareTerminal size={14} />, run: each(refs, (x) => openInstance(x)) },
      { label: "Color", icon: <Palette size={14} />, items: colorItems(refs, "") },
      { separator: true },
      { label: `Delete ${refs.length} instances`, icon: <Trash2 size={14} />, danger: true, run: () => void deleteInstances(refs) },
    ];
  }
  const running = isRunning(i);
  const rt = data().runtime[refKey(r)];
  const pr = prTag(i, rt?.prStatus) ?? (rt?.prStatus && rt.prStatus.prs.length ? {} : undefined);
  const presets = data().state?.fleets[r.fleet]?.settings?.layoutPresets ?? [];
  const off = (tip: string) => (running ? {} : { disabled: true, tip });
  return [
    { label: "Open shell", icon: <SquareTerminal size={14} />, hint: "Enter", run: () => openInstance(r) },
    {
      label: "Open in", icon: <Columns2 size={14} />, ...off("The instance is not running"), items: [
        { label: "A split to the right", icon: <Columns2 size={14} />, run: () => openInstance(r, { beside: activePanel(), direction: "right" }) },
        { label: "A split below", run: () => openInstance(r, { beside: activePanel(), direction: "below" }) },
        { label: "A floating panel", run: () => openInstance(r, { floating: true }) },
        { label: "A window of its own", icon: <AppWindow size={14} />, run: () => openInstance(r, { popout: true }) },
      ],
    },
    { label: "New session…", icon: <Plus size={14} />, hint: "a", ...off("The instance is not running"), run: () => newSession(r) },
    ...(presets.length ? [{ label: "New session from", icon: <Columns2 size={14} />, ...off("The instance is not running"), items: presets.map((p) => ({ label: p.name, run: () => void quickSession(r, p.name) })) }] : []),
    { separator: true },
    running
      ? { label: "Stop", icon: <Square size={14} />, hint: "s", run: () => void stopInstance(r) }
      : { label: "Start", icon: <Play size={14} />, hint: "s", disabled: !isStopped(i), tip: isBusy(i) ? "It is busy" : undefined, run: () => void startInstance(r) },
    { label: "Rebuild", icon: <Hammer size={14} />, hint: "R", run: () => void rebuildInstance(r) },
    { label: "Clone…", icon: <Copy size={14} />, hint: "C", run: () => cloneInstance(r) },
    { separator: true },
    { label: "VS Code", icon: <Code2 size={14} />, hint: "c", ...off("The instance is not running"), run: () => void openEditor(r) },
    { label: "VS Code (desktop)", icon: <ExternalLink size={14} />, run: () => void openDesktopEditor(r) },
    { label: "Browser", icon: <Globe size={14} />, hint: "b", ...off("The instance is not running"), run: () => void openBrowser(r) },
    { label: "Application", icon: <Boxes size={14} />, run: () => { makeActive(r); openApplication(); } },
    { label: "File browser", icon: <FolderOpen size={14} />, ...off("The instance is not running"), run: () => { makeActive(r); openFiles(); } },
    { label: "Port forwards…", icon: <Network size={14} />, hint: "p", ...off("The instance is not running"), run: () => portForward(r) },
    { label: "Plain shell", icon: <Terminal size={14} />, ...off("The instance is not running"), run: () => plainShell(r) },
    { label: "External terminal", icon: <ExternalLink size={14} />, hint: "o", run: () => void openTerminal(r) },
    { label: "Logs", icon: <FileText size={14} />, hint: "L", run: () => showLogs(r) },
    { label: "Copy files in…", icon: <FolderInput size={14} />, ...off("The instance is not running"), run: () => void pickAndCopy(r) },
    { label: "Copy a file out…", icon: <FolderInput size={14} />, ...off("The instance is not running"), run: () => void copyOut(r) },
    ...withSeparator(paneItems("instance", r)),
    ...(pr
      ? [
          { separator: true },
          { label: "Open pull request", icon: <GitPullRequest size={14} />, run: () => void openPr(r) },
          { label: "Ship pull request", icon: <Rocket size={14} />, disabled: !rt?.prStatus?.openCount, tip: rt?.prStatus?.openCount ? undefined : "Nothing to ship: the PR is closed or merged", run: () => void shipPr(r) },
        ]
      : []),
    { separator: true },
    { label: "Edit…", icon: <Pencil size={14} />, hint: "e", run: () => editInstance(r) },
    { label: "Tag…", icon: <Tag size={14} />, hint: "t", run: () => tagInstance(r) },
    { label: "Color", icon: <Palette size={14} />, items: colorItems([r], i.color ?? "") },
    { label: "Copy name", icon: <ClipboardCopy size={14} />, run: () => void copyText(refKey(r)).then(() => notify("success", "Copied")) },
    { separator: true },
    { label: "Delete", icon: <Trash2 size={14} />, hint: "d", danger: true, run: () => void deleteInstances([r]) },
  ];
}

const withSeparator = (items: MenuItem[]): MenuItem[] => (items.length ? [{ separator: true }, ...items] : []);

function colorItems(refs: Ref[], current: string): MenuItem[] {
  return INSTANCE_COLORS.map((c) => ({
    label: c || "default",
    checked: c === current,
    icon: <span className="menu-swatch" style={{ background: colorVar(c) ?? "var(--text)" }} />,
    run: each(refs, (r) => void setColor(r, c)),
  }));
}

function activePanel(): string | undefined {
  // Right-clicking Explorer makes it active. Split the workspace the user
  // was viewing, so the new session doesn't get half of the sidebar.
  return mainGroup()?.activePanel?.id ?? ui().activePanel;
}

async function pickAndCopy(r: Ref): Promise<void> {
  const paths = await host.pick({ title: `Copy into ${refKey(r)}`, multiple: true });
  if (!paths.length) return;
  const into = await prompt({ title: "Copy into", label: "Folder in the instance", value: "./", hint: "Relative to the workspace", submit: "Copy" });
  if (into) await copyIn(r, paths, into);
}

async function copyOut(r: Ref): Promise<void> {
  const path = await prompt({ title: `Copy out of ${refKey(r)}`, label: "Path in the instance", hint: "Relative to the workspace; goes to your downloads folder", placeholder: "README.md", submit: "Copy", maxLength: 1024 });
  if (!path) return;
  await attempt(async () => {
    const res = await bridge().call<{ path: string }>("copy.run", { src: { ...r, path }, dst: { path: "" } });
    notify("success", `Copied ${path} -> ${res.path}`);
    void host.showItem(res.path);
  }, `Copy of ${path} failed: `);
}

export function fleetMenu(f: Fleet): MenuItem[] {
  const auto = ui().prefs.automationMode[f.name];
  const focused = ui().focusFleet === f.name;
  const stopped = f.instances.filter(isStopped).map((i) => ({ fleet: f.name, instance: i.name }));
  const running = f.instances.filter(isRunning).map((i) => ({ fleet: f.name, instance: i.name }));
  return [
    { label: "New instance…", icon: <Plus size={14} />, hint: "a", run: () => void newInstance(f.name) },
    { label: "Fleet settings", icon: <Settings2 size={14} />, hint: "e", run: () => openFleet(f.name) },
    { separator: true },
    { label: auto ? "Show instances" : "Show automations", icon: <Zap size={14} />, hint: "m", run: () => toggleAuto(f.name) },
    { label: "Automation panel", icon: <Zap size={14} />, run: () => openAutomation(f.name) },
    { label: "New workflow", run: () => openWorkflow(f.name, "", `new-${Date.now().toString(36)}`) },
    { label: "Import workflow…", icon: <Upload size={14} />, run: () => void importWorkflow(f.name) },
    { label: focused ? "Show all fleets" : "Focus on this fleet", icon: <Crosshair size={14} />, hint: "f", run: () => toggleFocus(f.name) },
    ...withSeparator(paneItems("fleet", { fleet: f.name })),
    { separator: true },
    { label: `Start all stopped (${stopped.length})`, icon: <Play size={14} />, disabled: !stopped.length, run: each(stopped, (r) => void startInstance(r)) },
    {
      label: `Stop all running (${running.length})`, icon: <Square size={14} />, disabled: !running.length,
      run: () => void confirm({ title: "Stop all", body: `Stop the ${running.length} running instance(s) of ${f.name}?`, confirm: "Stop" }).then((ok) => ok && running.forEach((r) => void stopInstance(r))),
    },
    { label: "Copy repository URL", icon: <ClipboardCopy size={14} />, run: () => void copyText(f.remote).then(() => notify("success", "Copied")) },
    { separator: true },
    { label: "New fleet…", icon: <Plus size={14} />, hint: "n", run: () => newFleet() },
    { label: "Delete fleet", icon: <Trash2 size={14} />, hint: "d", danger: true, run: () => void deleteFleet(f) },
  ];
}

export function toggleAuto(fleet: string): void {
  setPrefs({ automationMode: { ...ui().prefs.automationMode, [fleet]: !ui().prefs.automationMode[fleet] } });
}

export function toggleFocus(fleet: string): void {
  useUI.setState({ focusFleet: ui().focusFleet === fleet ? undefined : fleet });
}

/** The instances of a fleet, and the sessions of each, to open in a place. */
export function openItems(f: Fleet, at: OpenOptions): MenuItem[] {
  if (!f.instances.length) return [{ label: "No instances", disabled: true }];
  return f.instances.map((i) => {
    const r = { fleet: f.name, instance: i.name };
    const item = { label: displayName(i), icon: <Dot tone={STATUS[i.status].tone} />, hint: isRunning(i) ? undefined : STATUS[i.status].word };
    return needsRecovery(r, i) ? { ...item, run: () => openInstance(r) } : { ...item, items: sessionItems(r, at) };
  });
}

function sessionItems(r: Ref, at: OpenOptions): MenuItem[] {
  const i = currentInstance(r);
  const running = isRunning(i);
  return [
    ...(running ? groupsOf(r) : []).map((g) => {
      const open = groupIsOpen(r, g);
      return {
        label: `${groupLabel(g)}${g.shipUrl ? " 🚢" : ""}`,
        icon: open ? <Dot tone="success" /> : <SquareTerminal size={14} />,
        hint: g.dead ? "saved" : open ? "open" : undefined,
        tip: g.dead ? "Saved, not running: opening it starts it again" : open ? "Moves it here" : undefined,
        run: () => openSessionGroup(r, g, at),
      };
    }),
    ...(running ? desktopsOf(r) : []).map((d) => ({
      label: d.name, icon: <Monitor size={14} />, hint: desktopLabel(d),
      tip: desktopPanel(r, d) ? "Moves it here" : undefined, run: () => openDesktop(r, d, at),
    })),
    ...(isStopped(i) ? [{ label: "Start", icon: <Play size={14} />, run: () => void startInstance(r) }] : []),
    { separator: true },
    { label: "New session…", icon: <Plus size={14} />, ...(running ? {} : { disabled: true, tip: "The instance is not running" }), run: () => newSession(r, at) },
  ];
}

export function sessionMenu(r: Ref, g: SessionGroup): MenuItem[] {
  const open = groupIsOpen(r, g);
  return [
    { label: open ? "Show" : "Open", icon: <SquareTerminal size={14} />, hint: "Enter", run: () => openSessionGroup(r, g) },
    { label: "Open to the right", icon: <Columns2 size={14} />, run: () => openSessionGroup(r, g, { beside: activePanel(), direction: "right" }) },
    { label: "Open in a window", icon: <AppWindow size={14} />, run: () => openSessionGroup(r, g, { popout: true }) },
    ...(open ? [{ label: "Close the view (the session runs on)", run: () => closePanels((k, p) => k === "group" && p["fleet"] === r.fleet && p["instance"] === r.instance && p["group"] === g.id) }] : []),
    { separator: true },
    { label: "Rename…", icon: <Pencil size={14} />, hint: "r", disabled: g.dead, run: () => void renameGroup(r, g) },
    ...(g.shipUrl ? [{ label: "Open its pull request", icon: <GitPullRequest size={14} />, run: () => void attempt(() => bridge().call("url.open", { url: g.shipUrl })) }] : []),
    { separator: true },
    { label: "Delete", icon: <Trash2 size={14} />, hint: "d", danger: true, run: () => void deleteGroup(r, g) },
  ];
}

export function desktopMenu(r: Ref, d: DesktopSession): MenuItem[] {
  const panel = desktopPanel(r, d);
  return [
    { label: panel ? "Show" : "Open", icon: <Monitor size={14} />, hint: "Enter", run: () => openDesktop(r, d) },
    { label: "Open to the right", icon: <Columns2 size={14} />, run: () => openDesktop(r, d, { beside: activePanel(), direction: "right" }) },
    { label: "Open in a window", icon: <AppWindow size={14} />, run: () => openDesktop(r, d, { popout: true }) },
    ...(panel ? [{ label: "Close the view (the desktop runs on)", run: () => void requestClose(panel.id) }] : []),
    { separator: true },
    { label: "Rename…", icon: <Pencil size={14} />, hint: "r", run: () => void renameDesktop(r, d) },
    { separator: true },
    { label: "Delete", icon: <Trash2 size={14} />, hint: "d", danger: true, run: () => void deleteDesktop(r, d) },
  ];
}

/** Runs the TUI's key for the selected row. */
export function treeKey(e: KeyboardEvent, sel: Selection | undefined): boolean {
  if (e.ctrlKey || e.metaKey || e.altKey) return false;
  const r: Ref | undefined = sel && "instance" in sel ? { fleet: sel.fleet, instance: sel.instance } : undefined;
  const fleet = sel ? data().state?.fleets[sel.fleet] : undefined;
  const group = r && sel?.kind === "session" ? groupsOf(r).find((g) => g.id === sel.group) : undefined;
  const desktop = r && sel?.kind === "desktop" ? desktopsOf(r).find((d) => d.id === sel.desktop) : undefined;
  if (sel?.kind === "automation" && itemKey(e, sel.fleet, sel.list, sel.name ?? "")) return true;
  switch (e.key) {
    case "n":
      newFleet();
      return true;
    case "m":
      if (fleet) toggleAuto(fleet.name);
      else notify("warning", "Select a fleet to toggle automation");
      return true;
    case "f":
      if (fleet) toggleFocus(fleet.name);
      else notify("warning", "Select a fleet to focus");
      return true;
    case "Escape":
    case "q":
      if (!ui().focusFleet) return false;
      useUI.setState({ focusFleet: undefined });
      return true;
    case "a":
      if (!fleet) notify("warning", "No fleet selected");
      else if (r) newSession(r);
      else if (ui().prefs.automationMode[fleet.name]) editItem(fleet.name, "triggers", "");
      else void newInstance(fleet.name);
      return true;
    case "e":
      if (sel?.kind === "fleet") openFleet(sel.fleet);
      else if (r && desktop) openDesktop(r, desktop);
      else if (sel?.kind === "desktop") notify("warning", "That desktop session has ended");
      else if (r) editInstance(r);
      else notify("warning", "Select an instance to edit");
      return true;
    case "r":
      if (r && group) void renameGroup(r, group);
      else if (r && desktop) void renameDesktop(r, desktop);
      else void refresh();
      return true;
    case "d":
    case "Delete":
      if (r && group) void deleteGroup(r, group);
      else if (r && desktop) void deleteDesktop(r, desktop);
      else if (r && sel?.kind === "instance") void deleteInstances(targetsOf(r));
      else if (sel?.kind === "fleet" && fleet) void deleteFleet(fleet);
      return true;
  }
  const byInstance: Record<string, (r: Ref) => void> = {
    s: (x) => targetsOf(x).forEach(toggleInstance), o: (x) => void openTerminal(x), c: (x) => void openEditor(x), C: cloneInstance, R: (x) => void rebuildInstance(x),
    b: (x) => void openBrowser(x), t: tagInstance, L: showLogs, p: portForward, S: (x) => void shipPr(x), P: (x) => void openPr(x),
  };
  const fn = byInstance[e.key];
  if (!fn) return false;
  if (r) fn(r);
  else notify("warning", "Select an instance");
  return true;
}
