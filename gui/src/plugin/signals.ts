// What happens in the window, for plugins to hear and to tell of.
import { useEffect, useRef, useState } from "react";
import type { AgentActivity, InstanceStatus } from "../api/proto.gen";
import { subjects, makeActive, type Subject } from "../dock/active";
import { dockApi, kindOf } from "../dock/dock";
import { parseRef, refKey, type Ref } from "../lib/instance";
import { data, useData } from "../store/data";
import { ui, useUI, type Selection } from "../store/ui";
import { currentTheme } from "../theme/current";
import { Bus, changes } from "./bus";

/** The window's own signals. */
export interface Signals {
  /** The active instance, or the active fleet when there is no `instance`. The
   * one that can be emitted: it changes what is active. */
  active: Subject | undefined;
  /** The panel the user is in. */
  panel: { id: string; kind: string; fleet?: string; instance?: string; plugin?: string; pane?: string } | undefined;
  /** An agent started working, waits for its user or went idle. */
  agent: Ref & { activity: AgentActivity; was: AgentActivity };
  /** An instance was created, changed its status or is gone (no `status`). */
  instance: Ref & { status: InstanceStatus | undefined; was: InstanceStatus | undefined };
  /** The connection to the daemon, or a switch to another one. */
  daemon: { connected: boolean; remote: boolean; key: string };
  theme: { id: string; dark: boolean };
}

type Own = keyof Signals;
/** A plugin's own signals have a name with a colon: "my-plugin:picked". */
export type Custom = `${string}:${string}`;
type Value<N extends string, T> = N extends Own ? Signals[N] : T;

const OWN: readonly Own[] = ["active", "panel", "agent", "instance", "daemon", "theme"];

const bus = new Bus(OWN, (e) => window.reportError(e));

/** Runs fn on every signal of that name until the result is called. */
export function onSignal<T = unknown, N extends Own | Custom = Own | Custom>(name: N, fn: (value: Value<N, T>) => void): () => void {
  return bus.on(name, fn as (v: never) => void);
}

/** The latest value of a signal, undefined before the first. */
export function lastSignal<T = unknown, N extends Own | Custom = Own | Custom>(name: N): Value<N, T> | undefined {
  return bus.latest(name) as Value<N, T> | undefined;
}

/** The latest value of a signal, in a component; fn runs on every new one. */
export function useSignal<T = unknown, N extends Own | Custom = Own | Custom>(name: N, fn?: (value: Value<N, T>) => void): Value<N, T> | undefined {
  const [value, setValue] = useState(() => lastSignal<T, N>(name));
  const latest = useRef(fn);
  latest.current = fn;
  useEffect(() => {
    setValue(() => lastSignal<T, N>(name));
    return onSignal<T, N>(name, (v) => {
      setValue(() => v);
      latest.current?.(v);
    });
  }, [name]);
  return value;
}

/** Emits a signal: "active" to change the active instance, or one of a plugin's. */
export function emit<T = unknown, N extends "active" | Custom = "active" | Custom>(name: N, value: Value<N, T>): void {
  if (name === "active") return makeActive(value as Subject | undefined);
  bus.check(name);
  if (bus.isOwn(name)) throw new Error(`the signal "${name}" is the window's own: only "active" can be emitted`);
  bus.tell(name, value);
}

// ---- the window's own -------------------------------------------------------------

const subject = (s: Selection | undefined): Subject | undefined => s && { fleet: s.fleet, ...("instance" in s ? { instance: s.instance } : {}) };

function panel(): Signals["panel"] {
  const p = ui().activePanel ? dockApi()?.getPanel(ui().activePanel!) : undefined;
  if (!p) return undefined;
  const { fleet, instance, plugin, pane } = { ...p.params, ...subjects.get(p.id) } as Record<string, string | undefined>;
  return { id: p.id, kind: kindOf(p), fleet, instance, plugin, pane };
}

function daemon(): Signals["daemon"] {
  const c = data().conn;
  return { connected: c?.state === "connected", remote: !!c?.remote, key: c?.endpoint.key ?? "" };
}

const theme = (): Signals["theme"] => ({ id: currentTheme().spec.id, dark: currentTheme().spec.dark });

export function startSignals(): void {
  const first: Pick<Signals, "active" | "panel" | "daemon" | "theme"> = { active: subject(ui().selection), panel: panel(), daemon: daemon(), theme: theme() };
  for (const [name, value] of Object.entries(first)) bus.start(name, value);
  useUI.subscribe((s, prev) => {
    if (s.selection !== prev.selection) bus.tellNew("active", subject(s.selection));
    if (s.activePanel !== prev.activePanel) bus.tellNew("panel", panel());
    if (s.prefs !== prev.prefs) bus.tellNew("theme", theme());
  });
  window.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => bus.tellNew("theme", theme()));
  useData.subscribe((s, prev) => {
    if (s.conn !== prev.conn) bus.tellNew("daemon", daemon());
    if (s.runtime !== prev.runtime) {
      for (const [key, rt] of Object.entries(s.runtime)) {
        const was = prev.runtime[key]?.agentActivity;
        if (was !== undefined && rt.agentActivity !== was) bus.tell("agent", { ...parseRef(key), activity: rt.agentActivity, was });
      }
    }
    // Not the first state there is, nor that of another daemon.
    if (s.state !== prev.state && s.state && prev.state) {
      for (const c of changes(statuses(prev.state), statuses(s.state))) bus.tell("instance", { ...parseRef(c.key), status: c.now, was: c.was });
    }
  });
}

type State = NonNullable<ReturnType<typeof data>["state"]>;

function statuses(s: State): Map<string, InstanceStatus> {
  return new Map(Object.values(s.fleets).flatMap((f) => f.instances.map((i) => [refKey({ fleet: f.name, instance: i.name }), i.status] as const)));
}
