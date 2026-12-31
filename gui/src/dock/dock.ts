// Opening, finding and arranging dock panels.
import type { DockviewApi, DockviewGroupPanel, IDockviewPanel } from "dockview-react";
import { NARROW } from "../application/width";
import type { ShellTarget } from "../application/model";
import type { Ref } from "../lib/instance";
import { compactFiles } from "../lib/files";
import type { ResolveWorkflowQuestionReply } from "../api/proto.gen";
import { data } from "../store/data";
import { notify, renameTab, setPrefs, ui, type SavedLayout } from "../store/ui";
import { intend } from "./active";

export interface PanelParams {
  explorer: Record<string, never>;
  dashboard: Record<string, never>;
  inspector: Record<string, never>;
  application: Record<string, never>;
  files: { preview?: { key: string; path: string } };
  filePreview: Record<string, never>;
  /** `tab` is the tab to show, again each time `at` changes. */
  activity: { tab?: ActivityTab; at?: number };
  ports: Record<string, never>;
  armada: Record<string, never>;
  settings: { section?: string };
  /** A session group: `sessions` is only set for a session of its own. */
  group: Ref & { group: string; grouped: boolean };
  /** The immutable id of a running desktop, independent of its label. */
  desktop: Ref & { desktop: string };
  shell: Ref & {
    n: number;
    application?: ShellTarget;
    applicationTarget?: { endpoint: string; containerId?: string };
    question?: ResolveWorkflowQuestionReply & { questionId: string; runId: string; workflow: string; stage: string; round: number };
  };
  local: { kind: string; arg?: string; title: string; n: number };
  logs: Ref;
  /** VS Code in the instance; `n` tells panels of one instance apart. */
  editor: Ref & { n: number };
  triggerLogs: { fleet: string; trigger: string };
  fleet: { fleet: string; section?: string };
  automation: { fleet: string; pick?: { kind: "trigger" | "agent"; name: string; at: number } };
  workflow: { fleet: string; name: string; draft?: string };
  runs: { fleet: string; workflow: string; run?: string; at?: number };
  /** A pane of one of the user's plugins, and where its plugin puts it. */
  plugin: { plugin: string; pane: string; fleet?: string; instance?: string; place?: Side };
}

export type Side = "left" | "right" | "below";
export type ActivityTab = "jobs" | "runs" | "messages";

export type PanelKind = keyof PanelParams;

/** Panels that start out beside the main area. */
const SIDE: Partial<Record<PanelKind, Side>> = {
  explorer: "left",
  inspector: "right",
  activity: "below",
};

const sideOf = (kind: PanelKind, params: object | undefined): Side | undefined => (kind === "plugin" ? (params as PanelParams["plugin"] | undefined)?.place : SIDE[kind]);

const SIZE: Partial<Record<PanelKind, { width?: number; height?: number }>> = {
  explorer: { width: 296 },
  inspector: { width: 316 },
  activity: { height: 220 },
};

let api: DockviewApi | undefined;
let lastMain: string | undefined;

export const dockApi = () => api;

export function setDockApi(a: DockviewApi): void {
  api = a;
  a.onDidActiveGroupChange((g) => {
    if (g && isMain(g)) lastMain = g.id;
  });
  keepSides(a);
}

/** Keeps the sidebars' widths when groups come and go or the window changes:
 * the grid would share the space out between all of them. */
function keepSides(a: DockviewApi): void {
  const width = new Map<string, number>();
  const sides = () => a.groups.filter((g) => g.api.location.type === "grid" && ["left", "right"].includes(groupSide(g) ?? ""));
  const remember = (only?: DockviewGroupPanel) => sides().forEach((g) => (!only || g === only) && g.api.width > 0 && width.set(g.id, g.api.width));
  const restore = () => {
    if (!a.groups.some((g) => g.api.location.type === "grid" && !isSidebar(g))) return;
    for (const g of sides()) {
      const w = width.get(g.id);
      if (w && Math.abs(w - g.api.width) > 1) g.api.setSize({ width: w });
    }
  };
  let timer: ReturnType<typeof setTimeout> | undefined;
  const later = () => {
    clearTimeout(timer);
    timer = setTimeout(restore, 0);
  };
  a.onDidAddGroup(later);
  a.onDidRemoveGroup(later);
  window.addEventListener("resize", later);
  // A dragged border is the user's own choice.
  let dragging = false;
  window.addEventListener("pointerdown", (e) => (dragging = e.target instanceof Element && !!e.target.closest(".dv-sash")), true);
  window.addEventListener("pointerup", () => dragging && setTimeout(remember, 0));
  a.onDidLayoutFromJSON(() => setTimeout(remember, 50));
  setTimeout(remember, 600);
  rememberSides = remember;
}

let rememberSides = (_only?: DockviewGroupPanel): void => undefined;

export const kindOf = (p: IDockviewPanel | { id: string }): PanelKind => p.id.split("|", 1)[0] as PanelKind;

/** A compact browser or application map can take the place of Explorer, even after its tab closes. */
function groupSide(g: DockviewGroupPanel): Side | undefined {
  const first = g.panels[0];
  if (!first) return;
  if (first.id === "application" && g.api.width < NARROW) return "left";
  if (first.id === "files" && compactFiles(g.api.width)) return "left";
  return sideOf(kindOf(first), first.params);
}

/** A group that a side panel started: it stays one with other tabs added. */
function isSidebar(g: DockviewGroupPanel): boolean {
  return !!groupSide(g);
}

/** The sidebar that another panel of its side joins. Nothing covers the explorer. */
function sidebar(side: Side): DockviewGroupPanel | undefined {
  return api?.groups.find((g) => {
    const first = g.panels[0];
    return first && g.api.location.type === "grid" && kindOf(first) !== "explorer" && sideOf(kindOf(first), first.params) === side;
  });
}

/** Whether panels open here unasked. What is opened from the explorer must not
 * cover it. */
function isMain(g: DockviewGroupPanel): boolean {
  return !isSidebar(g) && !(g.activePanel && kindOf(g.activePanel) === "explorer");
}

/** A panel's identity: opening the same one again raises it. */
export function panelId<K extends PanelKind>(kind: K, p: PanelParams[K]): string {
  const x = p as Record<string, unknown>;
  switch (kind) {
    case "files":
    case "settings":
    case "activity":
      return kind;
    case "fleet":
    case "automation":
      return `${kind}|${x["fleet"]}`;
    case "runs":
      return `${kind}|${x["fleet"]}|${x["workflow"]}`;
    case "workflow":
      return x["name"] ? `${kind}|${x["fleet"]}|${x["name"]}` : `${kind}|${x["fleet"]}||${x["draft"]}`;
    case "plugin":
      return [kind, x["plugin"], x["pane"], x["fleet"] ?? "", x["instance"] ?? ""].join("|");
    case "group":
      return [kind, x["fleet"], x["grouped"] === false ? `=${x["group"]}` : x["group"], x["instance"]].join("|");
    default: {
      const parts = Object.keys(x).filter((k) => k !== "title" && k !== "arg").sort().map((k) => String(x[k]));
      return [kind, ...parts].join("|");
    }
  }
}

export interface OpenOptions {
  /** In this group instead of the main area. */
  into?: string;
  /** In this panel's group. */
  beside?: string;
  /** On this side of the group, or as a tab of it. */
  direction?: "left" | "right" | "above" | "below" | "within";
  floating?: boolean;
  popout?: boolean;
  inactive?: boolean;
  /** Keeps it mounted while another tab covers it. */
  keep?: boolean;
  /** Its size beside the main area. */
  size?: { width?: number; height?: number };
}

export function mainGroup(browser?: DockviewGroupPanel): DockviewGroupPanel | undefined {
  if (!api) return undefined;
  // Never put a preview on top of the browser, even in a custom layout.
  const eligible = (g: DockviewGroupPanel) => isMain(g) && (!browser || (g !== browser && g.api.location.type === "grid"));
  const active = api.activeGroup;
  if (active && eligible(active)) return active;
  const groups = api.groups.filter(eligible);
  return groups.find((g) => g.id === lastMain) ?? groups.find((g) => g.api.location.type === "grid") ?? groups[0];
}

/** The group that the options ask for. */
function askedGroup(o: OpenOptions): DockviewGroupPanel | undefined {
  return (o.into ? api?.groups.find((g) => g.id === o.into) : undefined) ?? (o.beside ? api?.getPanel(o.beside)?.group : undefined);
}

const DROP = { left: "left", right: "right", above: "top", below: "bottom", within: "center" } as const;

/** Moves an open panel to where the options ask for it. */
function move(p: IDockviewPanel, o: OpenOptions): void {
  const group = askedGroup(o);
  const direction = o.direction ?? "within";
  if (o.floating) {
    if (p.api.location.type !== "floating") floatPanel(p);
  } else if (o.popout) {
    if (p.api.location.type !== "popout") void popout(p);
  } else if (group && (group !== p.group || (direction !== "within" && group.panels.length > 1))) {
    p.api.moveTo({ group, position: DROP[direction] });
  }
}

/** The panels opened by the user, as opposed to those a layout brought back. */
export const opened = new Set<string>();

/** Opens a panel, or raises it when it is open, moving it where it is asked for. */
export function openPanel<K extends PanelKind>(kind: K, params: PanelParams[K], title: string, opts: OpenOptions = {}): IDockviewPanel | undefined {
  if (!api) return undefined;
  const id = panelId(kind, params);
  const existing = api.getPanel(id);
  if (existing) {
    existing.api.updateParameters(params as Record<string, unknown>);
    move(existing, opts);
    if (!opts.inactive) {
      intend(id);
      existing.api.setActive();
      windowOf(existing)?.focus();
    }
    return existing;
  }
  opened.add(id);
  if (!opts.inactive) intend(id);
  const asked = askedGroup(opts);
  const side = asked ? undefined : sideOf(kind, params);
  const joined = side && kind !== "explorer" ? sidebar(side) : undefined;
  let position: Parameters<DockviewApi["addPanel"]>[0]["position"];
  let preserve: { group: DockviewGroupPanel; width: number } | undefined;
  if (asked) {
    position = { referenceGroup: asked, direction: opts.direction ?? "within" };
  } else if (joined) {
    position = { referenceGroup: joined, direction: "within" };
  } else if (side === "below" && mainGroup()) {
    position = { referenceGroup: mainGroup()!, direction: "below" };
  } else if (side) {
    position = { direction: side };
  } else {
    const browser = kind === "filePreview" ? api.getPanel("files")?.group : undefined;
    const g = mainGroup(browser);
    if (g) position = { referenceGroup: g, direction: "within" };
    else if (browser?.api.location.type === "grid") {
      // The first main tab makes the grid share the window out equally.
      // Restore the sidebar immediately so it stays in compact mode.
      preserve = { group: browser, width: browser.api.width };
      position = { referenceGroup: browser, direction: "right" };
    } else if (api.getPanel("explorer")) position = { referencePanel: "explorer", direction: "right" };
  }
  const panel = api.addPanel({
    id,
    component: kind,
    tabComponent: "tab",
    title,
    params: params as Record<string, unknown>,
    renderer: opts.keep || kind === "group" || kind === "shell" || kind === "local" || kind === "workflow" || kind === "editor" ? "always" : "onlyWhenVisible",
    minimumWidth: 160,
    minimumHeight: 80,
    inactive: opts.inactive,
    ...(opts.floating ? { floating: { width: 720, height: 460 } } : { position }),
  } as Parameters<DockviewApi["addPanel"]>[0]);
  if (preserve) {
    preserve.group.api.setSize({ width: preserve.width });
    rememberSides(preserve.group);
  }
  if (side && !joined && !opts.floating && position && "direction" in position) {
    panel.group.api.setSize(opts.size ?? SIZE[kind] ?? {});
    // Making room for it changed the others, which are put back.
    rememberSides(panel.group);
  }
  if (opts.popout) void popout(panel);
  return panel;
}

export function findPanel<K extends PanelKind>(kind: K, params: PanelParams[K]): IDockviewPanel | undefined {
  return api?.getPanel(panelId(kind, params));
}

/** What a panel has to keep when it closes, or, leaving, when all of them do. */
export interface CloseGuard {
  dirty: (leaving: boolean) => boolean;
  /** Saves it, or asks whether to drop it. */
  ask: (leaving: boolean) => Promise<boolean>;
}

/** Panels that ask before they close, by id. */
export const closeGuards = new Map<string, CloseGuard>();

/** Closes a panel, unless it has something to keep. */
export async function requestClose(id: string): Promise<void> {
  const guard = closeGuards.get(id);
  if (guard?.dirty(false) && !(await guard.ask(false))) return;
  api?.getPanel(id)?.api.close();
  // A tab opened again later starts with its own title.
  if (!api?.getPanel(id)) renameTab(id, "");
}

export function togglePanel<K extends PanelKind>(kind: K, params: PanelParams[K], title: string): void {
  const p = findPanel(kind, params);
  if (p) void requestClose(p.id);
  else openPanel(kind, params, title);
}

export function closePanels(match: (kind: PanelKind, params: Record<string, unknown>) => boolean): void {
  for (const p of [...(api?.panels ?? [])]) {
    if (match(kindOf(p), (p.params ?? {}) as Record<string, unknown>)) p.api.close();
  }
}

/** Moves a panel, or its whole group, into a window of its own. */
export async function popout(item: IDockviewPanel | DockviewGroupPanel): Promise<void> {
  const ok = await api?.addPopoutGroup(item, { popoutUrl: "popout.html" });
  if (!ok) notify("error", "Could not open a separate window");
}

export function floatPanel(p: IDockviewPanel): void {
  api?.addFloatingGroup(p, { width: 720, height: 460 });
}

export function windowOf(p: IDockviewPanel): Window | undefined {
  return p.view.content.element.ownerDocument.defaultView ?? undefined;
}

/** Sends a floated or popped out panel back to the main grid. */
export function dockPanel(p: IDockviewPanel): void {
  if (!api) return;
  const target = api.groups.find((g) => g.api.location.type === "grid" && isMain(g));
  if (target) p.api.moveTo({ group: target });
  else p.api.moveTo({ position: "right" });
}

// ---- layouts -------------------------------------------------------------------

/** Panels that belong to the daemon the GUI is on. */
const OF_DAEMON: PanelKind[] = ["group", "desktop", "shell", "logs", "editor", "triggerLogs", "fleet", "automation", "workflow", "runs"];
const ofDaemon = (kind: PanelKind, params: Record<string, unknown>) => OF_DAEMON.includes(kind) || (kind === "plugin" && !!params["fleet"]);

/** The daemon whose arrangement the dock holds. */
let endpoint = "";

export const endpointKey = (): string => data().conn?.endpoint.key ?? "";

/** Arranges the dock as it was left on this daemon. */
export function restoreDock(): void {
  if (!api) return;
  endpoint = endpointKey();
  const { docks, dock } = ui().prefs;
  const mine = docks[endpoint];
  let ok = false;
  try {
    const saved = mine ?? dock;
    if (saved) api.fromJSON(saved as Parameters<DockviewApi["fromJSON"]>[0]);
    ok = !!saved && api.panels.length > 0;
  } catch {
    ok = false;
  }
  if (!ok) defaultLayout();
  else if (!mine) closePanels(ofDaemon);
}

export function storeDock(): void {
  if (!api) return;
  const dock = api.toJSON();
  setPrefs({ dock, docks: { ...ui().prefs.docks, [endpoint]: dock } });
}

/** Leaves this daemon's arrangement for that of the one now connected to. */
export function switchDock(): void {
  const key = endpointKey();
  if (key === endpoint) return closePanels(ofDaemon);
  storeDock();
  // Popped out and floating windows stay with their panels.
  restoreDock();
}

/** Asks the panels that have something to keep. */
export async function guardsPass(leaving = false): Promise<boolean> {
  for (const [id, guard] of [...closeGuards]) if (api?.getPanel(id) && guard.dirty(leaving) && !(await guard.ask(leaving))) return false;
  return true;
}

let left = false;

/** Asks them once more, for good: the window is about to go. */
export async function leave(go: () => void): Promise<void> {
  if (!left && !(await guardsPass(true))) return;
  left = true;
  setTimeout(() => (left = false), 5000);
  go();
}

/** Keeps the window open while a panel has something to keep. */
export function holdUnload(e: BeforeUnloadEvent): void {
  if (left || ![...closeGuards].some(([id, g]) => api?.getPanel(id) && g.dirty(true))) return;
  e.preventDefault();
  void leave(() => window.close());
}

export function defaultLayout(): void {
  if (!api) return;
  api.clear();
  openPanel("dashboard", {}, "Dashboard");
  openPanel("explorer", {}, "Explorer");
  openPanel("inspector", {}, "Inspector");
  api.getPanel("dashboard")?.api.setActive();
  for (const k of ["explorer", "inspector"] as const) api.getPanel(k)?.group.api.setSize(SIZE[k]!);
  rememberSides();
}

/** Saves the arrangement as a layout, in the place of one of the same name. */
export function saveLayout(name: string): void {
  if (!api) return;
  const entry: SavedLayout = { name, dock: api.toJSON(), endpoint, saved: Date.now() };
  const { layouts } = ui().prefs;
  const at = layouts.findIndex((l) => l.name === name);
  setPrefs({ layouts: at < 0 ? [...layouts, entry] : layouts.map((l, i) => (i === at ? entry : l)), layout: name });
  notify("success", `Saved layout ${name}`);
}

function loadLayout(l: { dock: unknown; endpoint?: string }): void {
  if (!api) return;
  try {
    api.fromJSON(l.dock as Parameters<DockviewApi["fromJSON"]>[0]);
    if ((l.endpoint ?? "") !== endpoint) closePanels(ofDaemon);
    if (api.panels.length === 0) defaultLayout();
  } catch (e) {
    notify("warning", `That layout could not be restored: ${e instanceof Error ? e.message : String(e)}`);
    defaultLayout();
  }
}

/** Replaces the arrangement, unless an open panel has something to keep. */
export async function switchLayout(to: "default" | { name?: string; dock: unknown; endpoint?: string }): Promise<void> {
  if (!(await guardsPass())) return;
  if (to === "default") defaultLayout();
  else loadLayout(to);
  setPrefs({ layout: to === "default" ? "" : (to.name ?? "") });
}

export function deleteLayout(name: string): void {
  const { layouts, layout } = ui().prefs;
  setPrefs({ layouts: layouts.filter((l) => l.name !== name), layout: layout === name ? "" : layout });
}
