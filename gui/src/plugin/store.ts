// The user's plugins: what the bridge tells of them, and the code the window has
// loaded.
import type { ComponentType } from "react";
import { create } from "zustand";
import { bridge, errorText } from "../api/client";
import { notify, setPrefs, ui, useUI } from "../store/ui";
import { mapped } from "./sourcemap";

export interface PaneSpec {
  id: string;
  title: string;
  description?: string;
  icon?: string;
  /** What there is one of it for. */
  of: "app" | "fleet" | "instance";
  place: "main" | "left" | "right" | "below";
  width?: number;
  height?: number;
  export: string;
  keep?: boolean;
}

export interface Problem {
  text: string;
  file?: string;
  line?: number;
  column?: number;
  lineText?: string;
}

/** A plugin on disk (internal/gui/plugins). */
export interface PluginInfo {
  id: string;
  dir: string;
  name: string;
  description?: string;
  version?: string;
  author?: string;
  icon?: string;
  panes: PaneSpec[];
  /** Lists its panes in a submenu. */
  submenu?: boolean;
  errors: Problem[];
  warnings: Problem[];
  /** The last bundle that was built, "" of none. */
  hash: string;
  builtAt: string;
}

/** What a pane's component is given. */
export interface PaneProps {
  /** The fleet, of a pane that is of a fleet or an instance. */
  fleet?: string;
  /** The instance, of a pane that is of one. */
  instance?: string;
}

/** What a plugin's `activate` is given. */
export interface PluginContext {
  id: string;
  /** Its folder on this machine. */
  dir: string;
  /** Ends when the plugin is unloaded: turned off, removed or about to be replaced. */
  signal: AbortSignal;
  /** What the plugin keeps between runs (`useStored`). */
  store: { get<T>(key: string, initial?: T): T | undefined; set(key: string, value: unknown): void };
}

type Module = Record<string, unknown> & { activate?: (c: PluginContext) => void | (() => void) };

interface Loaded {
  hash: string;
  css: string;
  module: Module;
  unload: () => void;
  /** Counts the times it was loaded. */
  n: number;
}

export interface Failure {
  hash: string;
  message: string;
  stack: string;
}

interface Plugins {
  ready: boolean;
  dir: string;
  list: PluginInfo[];
  problem?: string;
  loaded: Record<string, Loaded>;
  /** Bundles that did not load; the one before is still in use. */
  failed: Record<string, Failure>;
  stored: Record<string, Record<string, unknown>>;
}

export const usePlugins = create<Plugins>(() => ({ ready: false, dir: "", list: [], loaded: {}, failed: {}, stored: {} }));

export const plugins = usePlugins.getState;
const set = usePlugins.setState;

export const pluginInfo = (id: string): PluginInfo | undefined => plugins().list.find((p) => p.id === id);
export const paneSpec = (plugin: string, pane: string): PaneSpec | undefined => pluginInfo(plugin)?.panes.find((p) => p.id === pane);
export const pluginIsOn = (id: string): boolean => !ui().prefs.pluginsOff[id];

/** Why an id cannot name a plugin, "" when it can. */
export const idProblem = (id: string): string => (/^[a-z0-9](?:[a-z0-9-]{0,46}[a-z0-9])?$/.test(id) ? "" : "Use lowercase letters, digits and dashes");

export function without<T>(all: Record<string, T>, key: string): Record<string, T> {
  const { [key]: _, ...rest } = all;
  return rest;
}

export function turnPlugin(id: string, on: boolean): void {
  const { pluginsOff } = ui().prefs;
  setPrefs({ pluginsOff: on ? without(pluginsOff, id) : { ...pluginsOff, [id]: true } });
}

/** The component a pane is, when its plugin exports one. */
export function paneComponent(l: Pick<Loaded, "module"> | undefined, spec: PaneSpec): ComponentType<PaneProps> | undefined {
  const c = l?.module[spec.export];
  return typeof c === "function" || (typeof c === "object" && c !== null) ? (c as ComponentType<PaneProps>) : undefined;
}

// ---- what a plugin keeps -----------------------------------------------------------

export function keep(id: string, key: string, value: unknown): void {
  const next = value === undefined ? without(plugins().stored[id] ?? {}, key) : { ...plugins().stored[id], [key]: value };
  set((s) => ({ stored: { ...s.stored, [id]: next } }));
  const timer = `${id}/${key}`;
  clearTimeout(keepTimers.get(timer));
  keepTimers.set(timer, setTimeout(() => {
    keepTimers.delete(timer);
    write(id, key);
  }, 300));
}

const keepTimers = new Map<string, ReturnType<typeof setTimeout>>();

function write(id: string, key: string): void {
  bridge()
    .call("plugins.store", { id, key, value: plugins().stored[id]?.[key] ?? null })
    .catch((e: unknown) => notify("error", `${pluginInfo(id)?.name ?? id}: ${errorText(e)}`));
}

/** Writes what is still waiting to be. */
function flush(): void {
  for (const [k, t] of keepTimers) {
    clearTimeout(t);
    const at = k.indexOf("/");
    write(k.slice(0, at), k.slice(at + 1));
  }
  keepTimers.clear();
}

// ---- errors --------------------------------------------------------------------------

/** Tells whoever writes a plugin how it does (its status file). */
const report = (r: { id: string; hash: string; kind: "loaded" | "failed" | "off" | "runtime"; pane?: string; message?: string; stack?: string }): Promise<unknown> =>
  bridge().call("plugins.report", r).catch(() => undefined);

const seen = new Map<string, number>();

/** Notes an error of a plugin's down for whoever writes it. */
export async function reportError(id: string, e: unknown, pane = ""): Promise<void> {
  const { message, stack } = describe(e);
  const hash = plugins().loaded[id]?.hash ?? "";
  // One that throws all the time is told of a few times.
  const key = `${id}/${hash}/${pane}/${message}`;
  const n = (seen.get(key) ?? 0) + 1;
  seen.set(key, n);
  if (n > 3) return;
  await report({ id, hash, kind: "runtime", pane, message, stack: await mapped(stack) });
}

export function describe(e: unknown): { message: string; stack: string } {
  return e instanceof Error ? { message: e.message, stack: e.stack ?? e.message } : { message: String(e), stack: "" };
}

/** The plugin whose code a stack goes through. */
export const pluginOfStack = (stack: string): string | undefined => /\/plugins\/([a-z0-9-]+)\/[0-9a-f]{16}\.js/.exec(stack)?.[1];

// ---- loading -------------------------------------------------------------------------

const base = window.location.protocol === "fleet-gui:" ? new URL("/plugins/", window.location.href).href : "fleet-gui://app/plugins/";
let count = 0;
const busy = new Map<string, string>();

/** Follows plugins that come, go, change or are turned on and off. */
export function startPlugins(): void {
  bridge().on<{ dir: string; plugins: PluginInfo[]; problem?: string }>("plugins", (p) => {
    const before = plugins().ready ? new Set(plugins().list.map((x) => x.id)) : undefined;
    set({ ready: true, dir: p.dir, list: p.plugins, problem: p.problem });
    if (before) for (const x of p.plugins) if (!before.has(x.id) && !imported.delete(x.id)) fresh.add(x.id);
    sync();
  });
  useUI.subscribe((s, prev) => {
    if (s.prefs.pluginsOff !== prev.prefs.pluginsOff || s.prefsLoaded !== prev.prefsLoaded) sync();
  });
  window.addEventListener("beforeunload", flush);
  const thrown = (e: unknown) => {
    const id = pluginOfStack(describe(e).stack);
    if (id) void reportError(id, e);
  };
  window.addEventListener("error", (e) => thrown(e.error));
  window.addEventListener("unhandledrejection", (e) => thrown(e.reason));
}

/** Plugins that were not there when the window opened. */
const fresh = new Set<string>();
/** Those that the user is importing, which is no news. */
export const imported = new Set<string>();
const newListeners = new Set<(p: PluginInfo) => void>();

/** Runs when a plugin that is new has been loaded. */
export function onNewPlugin(fn: (p: PluginInfo) => void): void {
  newListeners.add(fn);
}

function sync(): void {
  if (!plugins().ready || !ui().prefsLoaded) return;
  const there = new Set<string>();
  for (const p of plugins().list) {
    if (!pluginIsOn(p.id)) continue;
    there.add(p.id);
    const { loaded, failed } = plugins();
    if (p.hash && loaded[p.id]?.hash !== p.hash && failed[p.id]?.hash !== p.hash && busy.get(p.id) !== p.hash) void load(p, p.hash);
    // What did not load was undone.
    if (failed[p.id] && loaded[p.id]?.hash === p.hash && busy.get(p.id) === undefined) {
      set((s) => ({ failed: without(s.failed, p.id) }));
      void report({ id: p.id, hash: p.hash, kind: "loaded" });
    }
  }
  for (const id of new Set([...Object.keys(plugins().loaded), ...Object.keys(plugins().failed)])) {
    if (there.has(id)) continue;
    const info = pluginInfo(id);
    unload(id);
    if (info) void report({ id, hash: info.hash, kind: "off" });
  }
  for (const p of plugins().list) if (!pluginIsOn(p.id) && !offTold.has(p.id + p.hash)) {
    offTold.add(p.id + p.hash);
    void report({ id: p.id, hash: p.hash, kind: "off" });
  }
}

const offTold = new Set<string>();

function unload(id: string): void {
  busy.delete(id);
  const l = plugins().loaded[id];
  set((s) => ({ loaded: without(s.loaded, id), failed: without(s.failed, id) }));
  if (l) end(id, l);
}

function end(id: string, l: Loaded): void {
  try {
    l.unload();
  } catch (e) {
    void reportError(id, e);
  }
}

/** Loads a plugin's code once more. */
export function reloadPlugin(id: string): void {
  const p = pluginInfo(id);
  if (p?.hash && pluginIsOn(id)) void load(p, p.hash, true);
}

async function load(p: PluginInfo, hash: string, again = false): Promise<void> {
  const { id } = p;
  busy.set(id, hash);
  // It may have changed again, or be gone, by the time it is here.
  const current = () => busy.get(id) === hash;
  try {
    const module = (await import(/* @vite-ignore */ `${base}${id}/${hash}.js${again ? `?${++count}` : ""}`)) as Module;
    const stored = plugins().stored[id] ?? (await bridge().call<Record<string, unknown>>("plugins.stored", { id }));
    if (!current()) return;
    const spec = pluginInfo(id)?.panes ?? p.panes;
    for (const x of spec) {
      if (!paneComponent({ module }, x)) throw new Error(`pane "${x.id}": the plugin does not export a component as "${x.export}"`);
    }
    busy.delete(id);
    const before = plugins().loaded[id];
    if (before) end(id, before);
    const ctl = new AbortController();
    const l: Loaded = { hash, module, css: String(module["__fleetCss"] ?? ""), n: ++count, unload: () => ctl.abort() };
    set((s) => ({ loaded: { ...s.loaded, [id]: l }, failed: without(s.failed, id), stored: { ...s.stored, [id]: plugins().stored[id] ?? stored } }));
    await report({ id, hash, kind: "loaded" });
    activate(p, l, ctl);
    if (fresh.delete(id)) for (const fn of newListeners) fn(p);
  } catch (e) {
    if (!current()) return;
    busy.delete(id);
    const { message, stack } = describe(e);
    const failure = { hash, message, stack: await mapped(stack) };
    set((s) => ({ failed: { ...s.failed, [id]: failure } }));
    await report({ id, kind: "failed", ...failure });
  }
}

function activate(p: PluginInfo, l: Loaded, ctl: AbortController): void {
  if (typeof l.module.activate !== "function") return;
  const { id } = p;
  try {
    const stop = l.module.activate({
      id,
      dir: p.dir,
      signal: ctl.signal,
      store: { get: <T,>(key: string, initial?: T) => (plugins().stored[id]?.[key] as T | undefined) ?? initial, set: (key, value) => keep(id, key, value) },
    });
    l.unload = () => {
      ctl.abort();
      if (typeof stop === "function") stop();
    };
  } catch (e) {
    void reportError(id, e);
  }
}

/** What is wrong with a plugin, as text. */
export function problemText(p: PluginInfo): string {
  const failed = plugins().failed[p.id];
  return [...p.errors.map(problemLine), ...(failed ? [`It does not load: ${failed.message}`, failed.stack] : [])].join("\n");
}

export function problemLine(x: Problem): string {
  const at = x.file ? `${x.file}:${x.line ?? 1}:${(x.column ?? 0) + 1}: ` : "";
  return at + x.text + (x.lineText ? `\n    ${x.lineText.trimEnd()}` : "");
}
