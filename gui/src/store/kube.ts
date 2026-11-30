// Cluster connections: the tests, logins and saves that run on them.
import { create } from "zustand";
import { BridgeError, errorText, rpc, rpcStream, type Stream } from "../api/client";
import type { KubeCheck, KubeCluster, KubeClusterStatus, KubeDeviceCode, KubeNamespaceResult, TestKubeClusterRequest } from "../api/proto.gen";
import type { DeepPartial } from "../api/client";
import { fieldSource } from "../lib/kubeFields";
import { data, onSwitch, useData } from "./data";
import { notify } from "./ui";

export interface TestRun {
  running: boolean;
  checks: KubeCheck[];
  result?: KubeClusterStatus;
  error?: string;
}

export interface LoginRun {
  running: boolean;
  device?: KubeDeviceCode;
  error?: string;
}

interface KubeStore {
  tests: Record<string, TestRun>;
  logins: Record<string, LoginRun>;
}

export const useKube = create<KubeStore>(() => ({ tests: {}, logins: {} }));

const streams = new Map<string, Stream>();

onSwitch(() => {
  for (const s of streams.values()) s.cancel();
  streams.clear();
  revisions.clear();
  useKube.setState({ tests: {}, logins: {} });
});

export const clusterKey = (id: string) => `cluster:${id}`;
export const clusterLabel = (st: KubeClusterStatus | undefined) => `☸ ${st?.cluster?.displayName || st?.cluster?.id || "?"}`;
export const findCluster = (id: string) => data().clusters?.find((c) => c.cluster?.id === id);
export const useCluster = (id: string) => useData((s) => s.clusters?.find((c) => c.cluster?.id === id));

/** The newest revision replies named: the pushed list may lag behind. */
const revisions = new Map<string, bigint>();

/** Takes a reply's connection when it is newer than the one pushed. */
export function upsertCluster(st: KubeClusterStatus | undefined, health = false): void {
  const id = st?.cluster?.id;
  if (!st || !id) return;
  const rev = BigInt(st.cluster?.revision ?? "0");
  if (rev > (revisions.get(id) ?? 0n)) revisions.set(id, rev);
  const have = data().clusters ?? [];
  const at = have.findIndex((c) => c.cluster?.id === id);
  const next = [...have];
  if (at < 0) next.push(st);
  else if (BigInt(st.cluster?.revision ?? "0") > BigInt(have[at]!.cluster?.revision ?? "0")) next[at] = st;
  // A test's findings hold for the record there is.
  else if (health) next[at] = { ...st, cluster: have[at]!.cluster };
  else return;
  useData.setState({ clusters: next });
}

export function kubeError(e: unknown, what = "test"): string {
  if (e instanceof BridgeError) {
    if (e.code === "Unimplemented") return "this fleetd does not support Kubernetes connections";
    if (e.code === "DeadlineExceeded") return `the ${what} did not finish in time`;
    if (e.code === "Canceled") return "cancelled";
  }
  return errorText(e);
}

/** Runs a connection test; another one of the same key is cancelled. */
export async function runTest(key: string, request: DeepPartial<TestKubeClusterRequest>): Promise<TestRun> {
  streams.get(key)?.cancel();
  let run: TestRun = { running: true, checks: [] };
  const put = (r: TestRun) => {
    run = r;
    useKube.setState((s) => ({ tests: { ...s.tests, [key]: r } }));
  };
  put(run);
  const storage = request.testStorage || request.storageClasses?.length || request.cluster?.sharedStorageClass || (request.id && findCluster(request.id)?.cluster?.sharedStorageClass);
  const minutes = (request.deep ? 12 : 7) + (storage ? 9 : 0);
  const stream = rpcStream(
    "TestKubeCluster",
    request,
    (e) => {
      if (streams.get(key) !== stream) return;
      if (e.check) {
        const c = e.check;
        const checks = run.checks.some((x) => x.name === c.name) ? run.checks.map((x) => (x.name === c.name ? c : x)) : [...run.checks, c];
        put({ ...run, checks });
      }
      if (e.result) put({ ...run, result: e.result });
    },
    { timeoutMs: minutes * 60_000 },
  );
  streams.set(key, stream);
  let error = "";
  try {
    await stream.done;
    if (!run.result) error = "the test ended without a result";
  } catch (e) {
    error = kubeError(e);
  }
  if (streams.get(key) !== stream) return { ...run, running: false, error: "cancelled" };
  streams.delete(key);
  put({ ...run, running: false, error: error || undefined });
  if (run.result && request.id) upsertCluster(run.result, true);
  return run;
}

export function cancelTest(key: string): void {
  streams.get(key)?.cancel();
  streams.delete(key);
  useKube.setState((s) => {
    const tests = { ...s.tests };
    delete tests[key];
    return { tests };
  });
}

export async function testCluster(id: string, o: { deep?: boolean; storage?: boolean; classes?: string[] } = {}): Promise<void> {
  const st = findCluster(id);
  const name = clusterLabel(st);
  notify("info", o.storage ? "Testing the storage classes across two nodes (about a minute each)" : o.deep ? `Deep test: throwaway pods in ${st?.cluster?.namespace ?? ""} (minutes)` : `Testing ${name}…`);
  const run = await runTest(clusterKey(id), { id, deep: !!o.deep, testStorage: !!o.storage, storageClasses: o.classes ?? [] });
  if (run.error === "cancelled") return;
  if (run.error) notify("error", `Test failed: ${run.error}`);
  else notify(run.result?.state === "KUBE_CLUSTER_STATE_READY" ? "success" : "warning", `${name}: ${stateText(run.result)}`);
}

/** Logs in to a cluster with its plugin, on the daemon's host. */
export async function loginCluster(id: string): Promise<void> {
  const key = `login:${id}`;
  if (streams.has(key)) return;
  const name = clusterLabel(findCluster(id));
  const put = (r: LoginRun) => useKube.setState((s) => ({ logins: { ...s.logins, [id]: r } }));
  put({ running: true });
  notify("info", `Running the login plugin of ${name} on fleetd…`);
  let result: KubeClusterStatus | undefined;
  const stream = rpcStream(
    "LoginKubeCluster",
    { id },
    (e) => {
      if (streams.get(key) !== stream) return;
      if (e.deviceCode) put({ running: true, device: e.deviceCode });
      if (e.result) result = e.result;
    },
    { timeoutMs: 11 * 60_000 },
  );
  streams.set(key, stream);
  try {
    await stream.done;
    if (streams.get(key) !== stream) return;
    put({ running: false });
    upsertCluster(result, true);
    notify("success", `Logged in: ${name} is ${stateWord(result?.state)}`);
  } catch (e) {
    if (streams.get(key) !== stream) return;
    put({ running: false, error: kubeError(e, "login") });
    notify("error", `Login failed: ${kubeError(e, "login")}`);
  } finally {
    if (streams.get(key) === stream) streams.delete(key);
  }
}

// ---- saves -----------------------------------------------------------------------

const queues = new Map<string, Promise<unknown>>();

export class Conflict extends Error {}

/** Saves one field of a connection. Saves of one connection follow each other,
 * each on the revision the last one made. */
export function saveField(id: string, path: string, value: unknown): Promise<KubeNamespaceResult | undefined> {
  return update(id, [path], fieldSource(path, value));
}

function newest(id: string, pushed = "0"): string {
  const known = revisions.get(id) ?? 0n;
  return String(BigInt(pushed) > known ? BigInt(pushed) : known);
}

export function update(id: string, mask: string[], cluster: DeepPartial<KubeCluster>): Promise<KubeNamespaceResult | undefined> {
  const gen = data().conn?.gen;
  const next = (queues.get(id) ?? Promise.resolve())
    .catch(() => undefined)
    .then(async () => {
      const have = findCluster(id);
      if (!have || data().conn?.gen !== gen) throw new Error("That connection is gone");
      try {
        const r = await rpc("UpdateKubeCluster", { id, cluster, updateMask: mask.join(","), expectedRevision: newest(id, have.cluster?.revision) }, { timeoutMs: 45_000 });
        upsertCluster(r.cluster);
        return r.namespace;
      } catch (e) {
        if (e instanceof BridgeError && e.code === "Aborted") throw new Conflict("changed elsewhere meanwhile: showing the current value, try again");
        throw new Error(kubeError(e, "save"), { cause: e });
      }
    });
  queues.set(id, next);
  return next;
}

// ---- words -----------------------------------------------------------------------

export function stateWord(s: KubeClusterStatus["state"] | undefined): string {
  switch (s) {
    case "KUBE_CLUSTER_STATE_CHECKING":
      return "checking…";
    case "KUBE_CLUSTER_STATE_PLUGIN_MISSING":
      return "login plugin missing";
    case undefined:
    case "KUBE_CLUSTER_STATE_UNSPECIFIED":
      return "unknown";
  }
  return s.replace("KUBE_CLUSTER_STATE_", "").toLowerCase().replaceAll("_", " ");
}

export const usable = (s: KubeClusterStatus["state"] | undefined) => s === "KUBE_CLUSTER_STATE_READY" || s === "KUBE_CLUSTER_STATE_LIMITED";

export function stateText(st: KubeClusterStatus | undefined): string {
  if (!st) return "unknown";
  if (st.state === "KUBE_CLUSTER_STATE_LIMITED") return st.message || "limited";
  return st.message && !usable(st.state) ? `${stateWord(st.state)} (${st.message})` : stateWord(st.state);
}

export function checkLabel(name: string): string {
  return { admission_debug_caps: "debug caps", admission_unprivileged: "unprivileged", admission_privileged: "privileged" }[name] ?? name.replaceAll("_", " ");
}

/** Whether the connection logs in through a plugin. */
export function usesPlugin(st: KubeClusterStatus | undefined): boolean {
  if (!st) return false;
  if (st.state === "KUBE_CLUSTER_STATE_PLUGIN_MISSING" || !st.checks.length) return true;
  const c = st.checks.find((x) => x.name === "credentials");
  return !!c && (c.detail.startsWith("exec ") || c.fix.includes("login"));
}

export const namespaceMissing = (st: KubeClusterStatus | undefined) => !!st?.checks.some((c) => c.name === "namespace" && c.result === "KUBE_CHECK_RESULT_FAIL");

/** Whether the only thing a draft lacks is its namespace, which fleet makes. */
export function namespaceToCreate(checks: KubeCheck[]): boolean {
  const failed = checks.filter((c) => c.result === "KUBE_CHECK_RESULT_FAIL");
  return failed.length > 0 && failed.every((c) => c.name === "namespace");
}

export const draftUsable = (run: TestRun | undefined) => !!run && !run.error && (usable(run.result?.state) || namespaceToCreate(run.checks));
