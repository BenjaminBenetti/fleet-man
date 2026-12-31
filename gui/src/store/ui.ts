// The GUI's own state: what is selected, what is open, what the user prefers.
import type { MapMemory } from "../application/map/memory";
import type { ReactNode } from "react";
import { create } from "zustand";
import { bridge, errorText } from "../api/client";
import { refKey, type Ref } from "../lib/instance";
import { selectedRef, type Selection } from "../lib/selection";
import type { ThemeSpec } from "../theme/types";
import { withTabName } from "../dock/tabs";

export { selectedRef, type Selection };

export type Level = "info" | "success" | "warning" | "error";

export interface Message {
  id: number;
  level: Level;
  text: string;
  at: number;
}

export interface Prefs {
  theme: string;
  /** Follow the desktop's light or dark mode. */
  followSystem: boolean;
  lightTheme: string;
  darkTheme: string;
  customThemes: ThemeSpec[];
  uiScale: number;
  density: "comfortable" | "compact";
  termFont: string;
  termFontSize: number;
  termLineHeight: number;
  termCursor: "block" | "bar" | "underline";
  termScrollback: number;
  termWebgl: boolean;
  /** Programs in sessions draw images (Kitty graphics). */
  termImages: boolean;
  copyOnSelect: boolean;
  confirmClose: boolean;
  notifyAgents: boolean;
  /** Desktop alerts for workflow notifications. */
  notifyWorkflows: boolean;
  /** The workflow notifications read, by id. */
  seenNotifications: string[];
  nativeFrame: boolean;
  /** What a click on an instance does. */
  clickOpens: boolean;
  layouts: SavedLayout[];
  /** The saved layout last switched to or saved, by name; "" for none. */
  layout: string;
  /** The arrangement last shown, and that of each daemon by its key. */
  dock?: unknown;
  docks: Record<string, unknown>;
  expanded: Record<string, boolean>;
  collapsedFleets: Record<string, boolean>;
  /** Fleet names in Explorer order, by daemon endpoint. */
  fleetOrder: Record<string, string[]>;
  automationMode: Record<string, boolean>;
  /** The first-run check was read. */
  welcomed: boolean;
  /** The first-run check was shown and not yet closed: it comes back. */
  welcomePending: boolean;
  /** Last displayed instance per daemon, and its saved map per instance. */
  applicationLast: Record<string, string>;
  applicationMaps: Record<string, MapMemory>;
  workflowPositions: Record<string, Record<string, { x: number; y: number }>>;
  /** Plugins that are turned off. */
  pluginsOff: Record<string, boolean>;
}

export interface SavedLayout {
  name: string;
  dock: unknown;
  /** The daemon its instance panels belong to; "" is the local one. */
  endpoint?: string;
  /** When it was saved, in ms since the epoch. */
  saved?: number;
}

export const DEFAULT_PREFS: Prefs = {
  theme: "graphite-dimmed",
  followSystem: false,
  lightTheme: "daylight",
  darkTheme: "graphite-dimmed",
  customThemes: [],
  uiScale: 1,
  density: "comfortable",
  termFont: "",
  termFontSize: 13,
  termLineHeight: 1.15,
  termCursor: "block",
  termScrollback: 10000,
  termWebgl: true,
  termImages: true,
  copyOnSelect: false,
  confirmClose: false,
  notifyAgents: true,
  notifyWorkflows: true,
  seenNotifications: [],
  nativeFrame: false,
  clickOpens: false,
  layouts: [],
  layout: "",
  docks: {},
  expanded: {},
  collapsedFleets: {},
  fleetOrder: {},
  automationMode: {},
  welcomed: false,
  welcomePending: false,
  applicationLast: {},
  applicationMaps: {},
  workflowPositions: {},
  pluginsOff: {},
};

export interface DialogEntry {
  id: number;
  render: (close: () => void) => ReactNode;
  /** The window it shows in. */
  doc: Document;
}

interface UI {
  prefs: Prefs;
  prefsLoaded: boolean;
  /** The active instance or fleet (dock/active.ts). */
  selection?: Selection;
  /** Instances picked together (ctrl or shift click). */
  marked: string[];
  focusFleet?: string;
  messages: Message[];
  toasts: Message[];
  dialogs: DialogEntry[];
  palette: boolean;
  /** Session groups open in this client, by `fleet/instance/group`. */
  openGroups: Record<string, string>;
  /** The group whose panel was last active. */
  activeGroup?: string;
  /** The active dock panel. */
  activePanel?: string;
  /** Last group opened per instance. */
  lastGroup: Record<string, string>;
  /** Names given to tabs by hand, by panel id. Never saved: Fleet forgets
   * them when it quits. */
  tabNames: Record<string, string>;
  activeDoc: Document;
}

export const useUI = create<UI>(() => ({
  prefs: DEFAULT_PREFS,
  prefsLoaded: false,
  marked: [],
  messages: [],
  toasts: [],
  dialogs: [],
  palette: false,
  openGroups: {},
  lastGroup: {},
  tabNames: {},
  activeDoc: document,
}));

const set = useUI.setState;
export const ui = useUI.getState;

export const usePref = <K extends keyof Prefs>(k: K): Prefs[K] => useUI((s) => s.prefs[k]);

/** Shows tab id as name until Fleet quits; "" gives it its own title back. */
export function renameTab(id: string, name: string): void {
  if (!name.trim() && !(id in ui().tabNames)) return;
  set((s) => ({ tabNames: withTabName(s.tabNames, id, name) }));
}

let seq = 0;

/** Shows a message; errors and warnings stay until dismissed or replaced. */
export function notify(level: Level, text: string): void {
  if (!text) return;
  const m: Message = { id: ++seq, level, text, at: Date.now() };
  set((s) => ({
    messages: [m, ...s.messages].slice(0, 300),
    toasts: [...s.toasts.filter((t) => t.text !== text), m].slice(-4),
  }));
  const life = level === "error" ? 12000 : level === "warning" ? 9000 : 4500;
  setTimeout(() => dismissToast(m.id), life);
}

export function dismissToast(id: number): void {
  set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) }));
}

/** Runs fn and shows what went wrong. */
export async function attempt<T>(fn: () => Promise<T>, prefix = ""): Promise<T | undefined> {
  try {
    return await fn();
  } catch (e) {
    notify("error", prefix + errorText(e));
    return undefined;
  }
}

export async function loadPrefs(): Promise<void> {
  const saved = await bridge().call<Partial<Prefs>>("prefs.get");
  set({ prefs: { ...DEFAULT_PREFS, ...saved }, prefsLoaded: true });
}

let pendingPrefs: Partial<Prefs> = {};
let prefsTimer: ReturnType<typeof setTimeout> | undefined;

/** Changes preferences; they are written a moment later. */
export function setPrefs(p: Partial<Prefs>): void {
  set((s) => ({ prefs: { ...s.prefs, ...p } }));
  pendingPrefs = { ...pendingPrefs, ...p };
  clearTimeout(prefsTimer);
  prefsTimer = setTimeout(flushPrefs, 400);
}

export function flushPrefs(): Promise<unknown> {
  clearTimeout(prefsTimer);
  const values = pendingPrefs;
  pendingPrefs = {};
  if (Object.keys(values).length === 0) return Promise.resolve();
  return bridge()
    .call("prefs.set", values)
    .catch((e: unknown) => notify("error", `Could not save preferences: ${errorText(e)}`));
}

export function writePref(values: Record<string, unknown>): Promise<unknown> {
  return bridge().call("prefs.set", values);
}

export function select(selection: Selection | undefined): void {
  set({ selection, marked: [] });
}

/** The key of the active instance, or "". */
export const useActiveKey = (): string =>
  useUI((s) => {
    const r = selectedRef(s.selection);
    return r ? refKey(r) : "";
  });

// ---- dialogs -------------------------------------------------------------------

/** Opens a dialog over the window the user is in. */
export function openDialog(render: DialogEntry["render"]): number {
  const id = ++seq;
  set((s) => ({ dialogs: [...s.dialogs, { id, render, doc: s.activeDoc.defaultView ? s.activeDoc : document }] }));
  return id;
}

export function closeDialog(id: number): void {
  set((s) => ({ dialogs: s.dialogs.filter((d) => d.id !== id) }));
}

export const hasDialog = () => ui().dialogs.length > 0;

/** An open group's identity. A session of its own may have a group's name. */
export const groupKey = (r: Ref, group: string, grouped = true) => `${r.fleet}/${r.instance}/${grouped ? "" : "="}${group}`;
