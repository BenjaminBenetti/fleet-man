// The pane a plugin's component is in.
import { createContext, useContext, useEffect, useState } from "react";
import type { DockviewPanelApi } from "dockview-react";
import { subjects, type Subject } from "../dock/active";
import { requestClose } from "../dock/dock";
import type { Ref } from "../lib/instance";
import type { ThemeSpec } from "../theme/types";
import { keep, usePlugins, type PaneProps, type PaneSpec } from "./store";

interface InPane {
  plugin: string;
  spec: PaneSpec;
  fleet?: string;
  instance?: string;
  api: DockviewPanelApi;
  /** The theme it is shown in, when that is not the window's. */
  theme?: ThemeSpec;
}

export const PaneContext = createContext<InPane | undefined>(undefined);

export function useInPane(what: string): InPane {
  const c = useContext(PaneContext);
  if (!c) throw new Error(`${what} is only there in a plugin's pane`);
  return c;
}

/** The pane a component is in. */
export interface Pane extends PaneProps {
  /** The panel's id in the dock. */
  id: string;
  plugin: string;
  pane: string;
  /** The instance, of a pane that is of one. */
  instanceRef?: Ref;
  /** No other tab covers it. */
  visible: boolean;
  /** The user is in it. */
  active: boolean;
  /** The window it is in, which is another one once it was popped out. */
  window: Window;
  setTitle: (title: string) => void;
  close: () => void;
}

export function usePane(): Pane {
  const { plugin, spec, fleet, instance, api } = useInPane("usePane");
  const [, changed] = useState(0);
  useEffect(() => {
    const again = () => changed((n) => n + 1);
    const subs = [api.onDidVisibilityChange(again), api.onDidActiveChange(again), api.onDidLocationChange(again)];
    again();
    return () => subs.forEach((s) => s.dispose());
  }, [api]);
  return {
    id: api.id, plugin, pane: spec.id, fleet, instance,
    ...(fleet && instance ? { instanceRef: { fleet, instance } } : {}),
    visible: api.isVisible, active: api.isActive, window: api.getWindow(),
    setTitle: (t) => api.setTitle(t),
    close: () => void requestClose(api.id),
  };
}

/** Says what the pane is about now: that becomes the active instance or fleet
 * when the user goes into the pane. */
export function useAbout(s: Subject | undefined): void {
  const { api } = useInPane("useAbout");
  useEffect(() => {
    if (!s) return;
    subjects.set(api.id, { fleet: s.fleet, instance: s.instance });
    return () => void subjects.delete(api.id);
  }, [api, s?.fleet, s?.instance]);
}

/** State that the plugin keeps between runs; its panes share it. */
export function useStored<T>(key: string, initial: T): [T, (next: T | ((was: T) => T)) => void] {
  const { plugin } = useInPane("useStored");
  const value = usePlugins((s) => s.stored[plugin]?.[key]) as T | undefined;
  const now = () => (usePlugins.getState().stored[plugin]?.[key] as T | undefined) ?? initial;
  return [value ?? initial, (next) => keep(plugin, key, typeof next === "function" ? (next as (was: T) => T)(now()) : next)];
}

export interface Loading<T> {
  value?: T;
  error?: Error;
  loading: boolean;
  reload: () => void;
}

/** Loads something, again when deps change and, with `every`, each so many
 * milliseconds while the pane is visible. */
export function useLoad<T>(load: (signal: AbortSignal) => Promise<T>, deps: unknown[], opts: { every?: number } = {}): Loading<T> {
  const [state, setState] = useState<{ value?: T; error?: Error; loading: boolean }>({ loading: true });
  const [again, setAgain] = useState(0);
  const { visible } = usePane();
  const { every } = opts;
  useEffect(() => {
    setState({ loading: true });
  }, deps);
  useEffect(() => {
    if (every && !visible) return;
    const ctl = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const run = () => {
      setState((s) => ({ ...s, loading: true }));
      load(ctl.signal)
        .then(
          (value) => !ctl.signal.aborted && setState({ value, loading: false }),
          (e: unknown) => !ctl.signal.aborted && setState((s) => ({ ...s, error: e instanceof Error ? e : new Error(String(e)), loading: false })),
        )
        .finally(() => {
          if (every && !ctl.signal.aborted) timer = setTimeout(run, every);
        });
    };
    run();
    return () => {
      ctl.abort();
      clearTimeout(timer);
    };
  }, [...deps, again, every, every ? visible : true]);
  return { ...state, reload: () => setAgain((n) => n + 1) };
}
