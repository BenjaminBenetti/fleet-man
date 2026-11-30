// What a Kubernetes instance's row and recovery dialog say
// (internal/tui/kube_row.go, internal/kubeerr).
import type { Instance, InstanceRuntime, KubeClusterState, KubeClusterStatus, KubePublishedPort } from "../api/proto.gen";

const PREFIX = "kubernetes:";

/** Each error class as a row says it. */
export const CLASS_WORDS: Record<string, string> = {
  unreachable: "cluster unreachable",
  unauthorized: "cluster login expired",
  forbidden: "forbidden by the cluster",
  admission_denied: "admission denied",
  quota: "over quota",
  unsupported: "not supported on Kubernetes",
  misconfigured: "connection misconfigured",
  image_build: "image build failed",
  image_push: "image delivery failed",
  image_pull: "image pull failed",
  pvc_pending: "disk did not bind",
  unschedulable: "unschedulable",
  crash_loop: "crash loop",
  oomkilled: "out of memory",
  timeout: "timed out",
  cluster_missing: "cluster missing",
  interrupted: "interrupted",
  rebuild_failed: "rebuild failed",
  tampered: "pod tampered with",
  owner_conflict: "owner conflict",
  unavailable: "not available yet",
};

/** What to do about each class. */
export const CLASS_HINTS: Record<string, string> = {
  unreachable: "check that the cluster is up and reachable from the daemon host, then try again",
  unauthorized: "log in to the cluster again (Settings → Kubernetes → login on fleetd)",
  forbidden: "give the connection's identity the permissions `fleet cluster test` lists",
  admission_denied: "use a namespace whose admission allows the pod, or change the devcontainer",
  quota: "free room in the namespace's quota or the connection's caps, or raise them",
  unsupported: "change the devcontainer, or run this instance on the docker backend",
  misconfigured: "fix the connection's settings in Settings → Kubernetes",
  image_build: "fix the devcontainer build; the creation log has the build's output",
  image_push: "check the image delivery settings and the daemon host's registry login",
  image_pull: "check that the nodes can reach the image (registry, gateway, pull secret)",
  pvc_pending: "check the storage class; `kubectl describe pvc` says why the disk does not bind",
  unschedulable: "free or add a node that fits the instance, or lower its resources",
  crash_loop: "the instance keeps exiting; read its logs, fix it, then start it again",
  oomkilled: "raise the memory limit in Settings → Kubernetes (or the devcontainer's -m), then rebuild the instance",
  timeout: "the wait's FLEET_KUBE_*_TIMEOUT can be raised if the cluster is just slow",
  cluster_missing: "reconnect the cluster in Settings → Kubernetes, or destroy the instance",
  interrupted: "rebuild the instance to retry it, or destroy it",
  rebuild_failed: "fix the devcontainer and rebuild again; the creation log says what failed",
  tampered: "someone changed the instance's pod or StatefulSet; destroy the instance and create it again",
  owner_conflict: "another daemon owns this connection; stop it, or wait for its Lease to expire",
  unavailable: "this version of fleet cannot do that on Kubernetes yet",
};

export interface KubeError {
  /** The whole code ("kubernetes:unsupported:privileged"). */
  code: string;
  /** Its class ("unsupported"). */
  cls: string;
  /** What follows the code on its line. */
  detail: string;
}

export function parseKubeError(message: string | undefined): KubeError | undefined {
  const line = (message ?? "").split("\n", 1)[0]!.trim();
  if (!line.startsWith(PREFIX)) return undefined;
  const at = line.indexOf(": ");
  const code = at < 0 ? line : line.slice(0, at);
  const cls = code.slice(PREFIX.length).split(":", 1)[0]!;
  if (!(cls in CLASS_WORDS)) return undefined;
  return { code, cls, detail: at < 0 ? "" : line.slice(at + 2) };
}

const isKube = (i: Instance) => i.backend === "BACKEND_TYPE_KUBERNETES";

/** The error of a failed or parked Kubernetes instance, which the recovery
 * dialog explains. */
export function recoveryError(i: Instance): KubeError | undefined {
  if (!isKube(i) || (i.status !== "INSTANCE_STATUS_FAILED" && i.status !== "INSTANCE_STATUS_STOPPED")) return undefined;
  const e = parseKubeError(i.error);
  if (!e) return undefined;
  if (i.status === "INSTANCE_STATUS_STOPPED" && e.cls !== "oomkilled" && e.cls !== "crash_loop") return undefined;
  return e;
}

/** A running instance whose pod fleet refused as tampered with. */
export function podRecoveryError(i: Instance, rt: InstanceRuntime | undefined): KubeError | undefined {
  if (!isKube(i) || i.status !== "INSTANCE_STATUS_RUNNING") return undefined;
  const e = parseKubeError(rt?.kube?.podReason);
  return e?.cls === "tampered" ? e : undefined;
}

/** Whether a rebuild retries the failed instance's job. */
export function retryable(i: Instance): boolean {
  const e = recoveryError(i);
  return !!e && i.status === "INSTANCE_STATUS_FAILED" && (e.cls === "interrupted" || e.cls === "rebuild_failed");
}

/** A failed create that a rebuild retries although it has no container. */
export function retryRecord(i: Instance): boolean {
  return isKube(i) && i.status === "INSTANCE_STATUS_FAILED" && !!i.kubeKey;
}

export function usable(s: KubeClusterState): boolean {
  return s === "KUBE_CLUSTER_STATE_READY" || s === "KUBE_CLUSTER_STATE_LIMITED";
}

function podNote(reason: string): string {
  reason = reason.trim();
  if (!reason) return "";
  if (parseKubeError(reason)?.cls === "tampered") return "pod tampered with: refused";
  return reason.includes(" ") ? reason : `pod: ${reason}`;
}

function clusterNote(st: KubeClusterStatus | undefined): string {
  if (st?.state === "KUBE_CLUSTER_STATE_UNREACHABLE") return "cluster unreachable";
  if (st?.state === "KUBE_CLUSTER_STATE_UNAUTHORIZED") return "cluster login expired";
  return "";
}

const wildcard = (ip: string) => ip === "0.0.0.0" || ip === "::" || /^0*(:0*)*:0*$/.test(ip);

function portNote(p: KubePublishedPort, remote: boolean): string {
  if (p.error && !p.hostPort) return `instance port ${p.containerPort} not published: ${p.error}`;
  if (p.error) return `port ${p.hostPort} not published: ${p.error}`;
  if (remote && wildcard(p.address)) return `port ${p.hostPort} open on the daemon host's network (${p.address})`;
  return "";
}

/** The notes of an instance on a cluster, and whether its agent and stats are
 * to be shown as unknown. */
export function kubeNotes(i: Instance, rt: InstanceRuntime | undefined, st: KubeClusterStatus | undefined, remote: boolean): { notes: string[]; unknown: boolean } {
  if (!isKube(i)) return { notes: [], unknown: rt?.agentActivity === "AGENT_ACTIVITY_UNKNOWN" };
  const failed = recoveryError(i);
  if (failed) {
    const words = CLASS_WORDS[failed.cls]!;
    if (i.status === "INSTANCE_STATUS_STOPPED") {
      const notes = [`parked: ${words}`];
      if (rt?.kube) pushMove(notes, rt);
      return { notes, unknown: false };
    }
    return { notes: [retryable(i) ? `${words} · rebuild retries it` : words], unknown: false };
  }
  if (i.status !== "INSTANCE_STATUS_RUNNING") return { notes: [], unknown: false };
  const k = rt?.kube;
  const cluster = clusterNote(st);
  const notes: string[] = [];
  const add = (n: string) => {
    if (n && !notes.some((x) => x === n || x.startsWith(n))) notes.push(n);
  };
  add(podNote(k?.podReason ?? ""));
  if (rt) pushMove(notes, rt);
  if (k?.agent === "KUBE_AGENT_STATE_RECONNECTING" && !cluster) add("agent reconnecting");
  add(cluster);
  if (k?.restartCause) {
    add((k.sessionsEnded ? "restarted: out of memory, sessions ended" : `sessions reset: ${k.restartCause}`) + (k.restartHint ? ` (${k.restartHint})` : ""));
  }
  if (rt?.shareSync?.state === "SHARE_SYNC_STATE_PAUSED") add(`sync paused: ${rt.shareSync.reason}`);
  for (const p of k?.publishedPorts ?? []) add(portNote(p, remote));
  const unknown = rt?.agentActivity === "AGENT_ACTIVITY_UNKNOWN" || !!cluster || k?.agent === "KUBE_AGENT_STATE_UNKNOWN";
  return { notes, unknown };
}

function pushMove(notes: string[], rt: InstanceRuntime): void {
  const k = rt.kube;
  if (k?.nodeCordonedMoving) notes.push("node cordoned: fleet moving");
  else if (k?.moveBlocked) notes.push(`node cordoned: fleet can't move (${k.moveBlocked})`);
}

/** The cluster editor's field that fixes an error, and the button's label. */
export function kubeFix(e: KubeError): { label: string; field: string } | undefined {
  switch (e.cls) {
    case "oomkilled":
      return { label: "Raise memory (cluster resources)", field: "memoryLimit" };
    case "quota":
      return { label: "Raise the quotas (cluster resources)", field: "maxInstances" };
    case "unschedulable":
      return e.detail.includes("volume attach limit")
        ? { label: "Switch the shared storage class (cluster storage)", field: "sharedStorageClass" }
        : { label: "Lower the requests (cluster resources)", field: "resources.cpuRequest" };
    case "admission_denied":
      return { label: "Review security (cluster settings)", field: "allowPrivileged" };
    case "unsupported":
      return e.code === "kubernetes:unsupported:privileged" || e.code === "kubernetes:unsupported:dood-needs-privileged"
        ? { label: "Allow privileged pods (cluster settings)", field: "allowPrivileged" }
        : undefined;
    case "pvc_pending":
      return { label: "Pick a storage class (cluster storage)", field: "storageClass" };
    case "image_pull":
    case "image_push":
      return { label: "Change image delivery (cluster image)", field: "image.mode" };
    case "unauthorized":
    case "unreachable":
    case "forbidden":
    case "misconfigured":
    case "owner_conflict":
      return { label: "Open the cluster connection", field: "" };
  }
  return undefined;
}

/** What happened, for the recovery dialog's title. */
export function kubeWhat(e: KubeError, refusedCreate: boolean): string {
  switch (e.cls) {
    case "oomkilled":
      return "kept running out of memory";
    case "crash_loop":
      return "kept crashing";
    case "interrupted":
      return "was interrupted";
    case "rebuild_failed":
      return "failed to rebuild";
    case "tampered":
      return "has a pod fleet did not make";
    case "quota":
      return refusedCreate ? "has no room under the quotas" : "is over quota";
  }
  return `failed: ${CLASS_WORDS[e.cls]}`;
}
