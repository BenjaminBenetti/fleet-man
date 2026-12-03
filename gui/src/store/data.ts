// The daemon's state as the bridge pushes it.
import { useMemo } from "react";
import { create } from "zustand";
import { bridge } from "../api/client";
import type {
  ActiveJobs, AutomationAgentStatus, AutomationStatus, Config, Fleet, GroupLayout, Instance, InstanceRuntime, JobSummary, KubeClusters,
  KubeClusterStatus, MicSources, OutputTargets, RemoteMcpStatus, RuntimeChanged, State, StateChanged, UnknownSSHHostKey, WorkflowNotification,
  WorkflowNotifications,
} from "../api/proto.gen";
import { parseRef, refKey, type Ref } from "../lib/instance";

export interface Endpoint {
  kind: "local" | "gateway" | "ssh" | "server";
  url?: string;
  key: string;
}

export interface Conn {
  state: "connecting" | "connected" | "error";
  gen: number;
  serverVersion?: string;
  error?: { code: string; message: string };
  remote: boolean;
  gateway: boolean;
  ssh: boolean;
  endpoint: Endpoint;
}

export interface ArmadaEntry {
  key: string;
  name: string;
  kind: Endpoint["kind"];
  url?: string;
  badge?: string;
  env?: boolean;
  current?: boolean;
  registered?: boolean;
  forwardAgent?: boolean;
  status: { state: "" | "pinging" | "connected" | "error"; detail?: string };
}

export interface ForwardView {
  local: number;
  remote: number;
  browserProxy: boolean;
  halfClose: boolean;
  label: string;
}

export interface CopyRequest {
  id: string;
  fleet: string;
  instance: string;
  src: string;
  dst: string;
  dstLabel: string;
  open: boolean;
  effects: string[] | null;
}

export interface HostKeyPrompt {
  id: string;
  origin: "connect" | "add" | "ping" | "git";
  key: UnknownSSHHostKey;
  busy: boolean;
  queued: number;
}

export interface MicStatus {
  state: string;
  instances: string[] | null;
  detail?: string;
  fellBack?: boolean;
  standInFor?: string;
}

export interface AppInfo {
  version: string;
  platform: string;
  hostname: string;
  home: string;
  micClient: string;
  firstRun: boolean;
  agent: string;
  hasGh: boolean;
  fleetDir: string;
  tmux: boolean;
}

interface Data {
  bridgeUp: boolean;
  ready: boolean;
  app?: AppInfo;
  conn?: Conn;
  state?: State;
  runtime: Record<string, InstanceRuntime>;
  config?: Config;
  remoteMcp?: RemoteMcpStatus;
  micSources?: MicSources;
  outputTargets?: OutputTargets;
  clusters?: KubeClusterStatus[];
  jobs: Record<string, JobSummary>;
  automation: AutomationAgentStatus[];
  /** The latest notifications of the workflows' notify stages, newest first;
   * unset until the daemon told them. */
  notifications?: WorkflowNotification[];
  armada: { entries: ArmadaEntry[]; loaded: boolean; error: string };
  forwards: Record<string, ForwardView[]>;
  copyRequests: CopyRequest[];
  hostKey: HostKeyPrompt | null;
  mic?: MicStatus;
  output?: { detail: string };
  agent?: { state: string; uses?: number; detail?: string };
  update?: { version: string };
  releaseNotes?: { version: string; body: string };
  /** What the user asked for and the daemon has not confirmed yet. */
  optimistic: Record<string, { status: Instance["status"]; until: number; was: Instance["status"] }>;
  hiddenFleets: Record<string, true>;
}

export const useData = create<Data>(() => ({
  bridgeUp: false,
  ready: false,
  runtime: {},
  jobs: {},
  automation: [],
  armada: { entries: [], loaded: false, error: "" },
  forwards: {},
  copyRequests: [],
  hostKey: null,
  optimistic: {},
  hiddenFleets: {},
}));

const set = useData.setState;
export const data = useData.getState;

/** Listeners run on a switch to another daemon: nothing of it is known yet, and
 * nothing of the previous one is left. */
const switchListeners = new Set<() => void>();
export function onSwitch(fn: () => void): () => void {
  switchListeners.add(fn);
  return () => switchListeners.delete(fn);
}

function mergeRuntime(prev: Record<string, InstanceRuntime>, list: InstanceRuntime[]): Record<string, InstanceRuntime> {
  const next = { ...prev };
  for (const r of list) next[`${r.fleet}/${r.instance}`] = r;
  return next;
}

/** Drops optimistic statuses the daemon has overtaken. */
function settle(state: State): Data["optimistic"] {
  const out: Data["optimistic"] = {};
  const now = Date.now();
  for (const [key, o] of Object.entries(data().optimistic)) {
    const i = instanceIn(state, parseRef(key));
    if (i && i.status === o.was && now < o.until) out[key] = o;
  }
  return out;
}

export function instanceIn(state: State | undefined, ref: Ref): Instance | undefined {
  return state?.fleets[ref.fleet]?.instances.find((i) => i.name === ref.instance);
}

export function connectData(): void {
  const b = bridge();
  b.onConnection = (up) => {
    set({ bridgeUp: up });
    if (up) void b.call<AppInfo>("app.info").then((app) => set({ app }));
  };
  b.on("ready", () => set({ ready: true }));
  b.on<Conn>("conn", (conn) => {
    const prev = data().conn;
    // A connection that is being retried keeps the version it last reported.
    const same = prev?.gen === conn.gen;
    const next = { ...conn, serverVersion: conn.serverVersion || (same ? prev.serverVersion : undefined) };
    if (prev && !same) {
      set({
        conn: next, state: undefined, runtime: {}, config: undefined, remoteMcp: undefined, micSources: undefined, outputTargets: undefined,
        clusters: undefined, jobs: {}, automation: [], notifications: undefined, optimistic: {}, hiddenFleets: {},
      });
      for (const fn of switchListeners) fn();
    } else set({ conn: next });
  });
  b.on<StateChanged>("stateChanged", (e) => {
    const state = e.state;
    if (!state) return;
    set({ state, optimistic: settle(state) });
  });
  b.on<RuntimeChanged>("runtimeSnapshot", (e) => set((s) => ({ runtime: mergeRuntime(s.runtime, e.runtime) })));
  b.on<RuntimeChanged>("runtimeChanged", (e) => set((s) => ({ runtime: mergeRuntime(s.runtime, e.runtime) })));
  b.on<RemoteMcpStatus>("remoteMcpStatus", (remoteMcp) => set({ remoteMcp }));
  b.on<MicSources>("micSources", (micSources) => set({ micSources }));
  b.on<OutputTargets>("outputTargets", (outputTargets) => set({ outputTargets }));
  b.on<KubeClusters>("kubeClusters", (e) => set({ clusters: e.clusters }));
  b.on<ActiveJobs>("activeJobs", (e) => set({ jobs: Object.fromEntries(e.jobs.map((j) => [`${j.fleet}/${j.instance}`, j])) }));
  b.on<AutomationStatus>("automationStatus", (e) => set({ automation: e.agents }));
  b.on<WorkflowNotifications>("workflowNotifications", (e) => set({ notifications: e.notifications ?? [] }));
  b.on<Config>("config", (config) => set({ config }));
  b.on<Data["armada"]>("armada", (armada) => set({ armada: { ...armada, entries: armada.entries ?? [] } }));
  b.on<Data["forwards"]>("forwards", (forwards) => set({ forwards }));
  b.on<CopyRequest[]>("copyRequests", (copyRequests) => set({ copyRequests }));
  b.on<HostKeyPrompt | null>("hostKey", (hostKey) => set({ hostKey }));
  b.on<MicStatus>("micStatus", (mic) => set({ mic }));
  b.on<{ detail: string }>("outputStatus", (output) => set({ output }));
  b.on<Data["agent"]>("agentStatus", (agent) => set({ agent }));
  b.on<Data["update"]>("update", (update) => set({ update }));
  b.on<Data["releaseNotes"]>("releaseNotes", (releaseNotes) => set({ releaseNotes }));
}

/** Shows an instance in a status until the daemon reports one (or a while passed). */
export function markOptimistic(ref: Ref, status: Instance["status"]): void {
  const was = instanceIn(data().state, ref)?.status;
  if (!was) return;
  const until = Date.now() + 15000;
  set((s) => ({ optimistic: { ...s.optimistic, [refKey(ref)]: { status, was, until } } }));
  setTimeout(() => data().optimistic[refKey(ref)]?.until === until && clearOptimistic(ref), 15000);
}

export function clearOptimistic(ref: Ref): void {
  set((s) => {
    const { [refKey(ref)]: _gone, ...rest } = s.optimistic;
    return { optimistic: rest };
  });
}

// ---- selectors -----------------------------------------------------------------

export function withOptimism(i: Instance, fleet: string, optimistic: Data["optimistic"]): Instance {
  const o = optimistic[`${fleet}/${i.name}`];
  return o && o.was === i.status && Date.now() < o.until ? { ...i, status: o.status } : i;
}

export function useFleets(): Fleet[] {
  const state = useData((s) => s.state);
  const optimistic = useData((s) => s.optimistic);
  const hidden = useData((s) => s.hiddenFleets);
  return useMemo(
    () =>
      Object.values(state?.fleets ?? {})
        .filter((f) => !hidden[f.name])
        .sort((a, b) => (a.name < b.name ? -1 : 1))
        .map((f) => ({ ...f, instances: f.instances.map((i) => withOptimism(i, f.name, optimistic)) })),
    [state, optimistic, hidden],
  );
}

export function useFleet(name: string): Fleet | undefined {
  return useFleets().find((f) => f.name === name);
}

export function useInstance(ref: Ref | undefined): Instance | undefined {
  const i = useData((s) => (ref ? instanceIn(s.state, ref) : undefined));
  const o = useData((s) => (ref ? s.optimistic[refKey(ref)] : undefined));
  return useMemo(() => (i && ref && o ? withOptimism(i, ref.fleet, { [refKey(ref)]: o }) : i), [i, o, ref?.fleet, ref?.instance]);
}

export function currentInstance(ref: Ref): Instance | undefined {
  const i = instanceIn(data().state, ref);
  return i ? withOptimism(i, ref.fleet, data().optimistic) : undefined;
}

export function useRuntime(ref: Ref | undefined): InstanceRuntime | undefined {
  return useData((s) => (ref ? s.runtime[refKey(ref)] : undefined));
}

export function savedLayouts(state: State | undefined, ref: Ref): GroupLayout[] {
  return Object.entries(state?.groupLayouts ?? {})
    .filter(([key, l]) => l.instanceName === ref.instance && (l.fleetName ? l.fleetName === ref.fleet : key.startsWith(`${ref.fleet}/`)))
    .map(([, l]) => l);
}

export function useLayouts(ref: Ref): GroupLayout[] {
  const layouts = useData((s) => s.state?.groupLayouts);
  return useMemo(() => savedLayouts({ groupLayouts: layouts ?? {} } as State, ref), [layouts, ref.fleet, ref.instance]);
}

export const isRemote = () => !!data().conn?.remote;
