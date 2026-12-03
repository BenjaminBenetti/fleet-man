import type { AgentActivity, AgentTool, BackendType, DeployTarget, Fleet, Instance, InstanceRuntime, InstanceStatus, JobStep, KubeClusterStatus, PrRef, PrReviewState, PrStatus } from "../api/proto.gen";

export interface Ref {
  fleet: string;
  instance: string;
}

export const refKey = (r: Ref) => `${r.fleet}/${r.instance}`;

export function parseRef(key: string): Ref {
  const at = key.indexOf("/");
  return { fleet: key.slice(0, at), instance: key.slice(at + 1) };
}

export const displayName = (i: Instance) => i.displayName || i.name;

export type Tone = "success" | "warning" | "danger" | "info" | "neutral" | "accent" | "merged" | "ship";

export const STATUS: Record<InstanceStatus, { word: string; tone: Tone; busy: boolean }> = {
  INSTANCE_STATUS_UNSPECIFIED: { word: "unknown", tone: "neutral", busy: false },
  INSTANCE_STATUS_CREATING: { word: "creating", tone: "warning", busy: true },
  INSTANCE_STATUS_CLONING: { word: "cloning", tone: "warning", busy: true },
  INSTANCE_STATUS_RUNNING: { word: "running", tone: "success", busy: false },
  INSTANCE_STATUS_STOPPED: { word: "stopped", tone: "neutral", busy: false },
  INSTANCE_STATUS_FAILED: { word: "failed", tone: "danger", busy: false },
  INSTANCE_STATUS_STOPPING: { word: "stopping", tone: "warning", busy: true },
  INSTANCE_STATUS_STARTING: { word: "starting", tone: "warning", busy: true },
  INSTANCE_STATUS_DELETING: { word: "deleting", tone: "warning", busy: true },
  INSTANCE_STATUS_REBUILDING: { word: "rebuilding", tone: "warning", busy: true },
};

export const isRunning = (i: Instance | undefined) => i?.status === "INSTANCE_STATUS_RUNNING";
export const isStopped = (i: Instance | undefined) => i?.status === "INSTANCE_STATUS_STOPPED";
export const isFailed = (i: Instance | undefined) => i?.status === "INSTANCE_STATUS_FAILED";
export const isBusy = (i: Instance | undefined) => !!i && STATUS[i.status].busy;

/** Job steps in words (internal/fleet/job_step.go). */
export function stepLabel(step: JobStep | undefined): string {
  return STEPS[step ?? "JOB_STEP_UNSPECIFIED"] ?? "";
}

const STEPS: Record<JobStep, string> = {
  JOB_STEP_UNSPECIFIED: "",
  JOB_STEP_VALIDATE_BACKEND: "checking backend",
  JOB_STEP_BUILD_BACKEND: "preparing backend",
  JOB_STEP_GIT_CLONE: "cloning repository",
  JOB_STEP_RESOLVE_MOUNTS: "preparing mounts",
  JOB_STEP_CONTROL_MOUNT: "preparing control socket",
  JOB_STEP_BACKEND_UP: "starting container",
  JOB_STEP_STAGE_FLEET_LAUNCH: "installing fleet",
  JOB_STEP_STAGE_FLEET_RC: "installing fleet.rc",
  JOB_STEP_APPLY_MOUNT_SYMLINKS: "linking agent state",
  JOB_STEP_INSTALL_DOTFILES: "installing dotfiles",
  JOB_STEP_RUN_STARTUP_SCRIPTS: "running startup scripts",
  JOB_STEP_INSTALL_CLAUDE_HOOKS: "installing agent hooks",
  JOB_STEP_COPY_WORKSPACE: "copying workspace",
  JOB_STEP_BACKEND_CLONE: "cloning container",
  JOB_STEP_BACKEND_DOWN: "removing container",
  JOB_STEP_REMOVE_WORKSPACE: "removing workspace",
  JOB_STEP_BACKEND_START: "starting",
  JOB_STEP_MARK_RUNNING: "finishing",
  JOB_STEP_DONE: "done",
  JOB_STEP_IMAGE_BUILD: "building image",
  JOB_STEP_IMAGE_DELIVER: "delivering image",
  JOB_STEP_APPLY_MANIFESTS: "applying manifests",
  JOB_STEP_WAIT_POD: "waiting for pod",
  JOB_STEP_SEED: "seeding disk",
  JOB_STEP_LIFECYCLE_HOOKS: "running lifecycle hooks",
  JOB_STEP_EXPORT_WORKSPACE: "exporting workspace",
  JOB_STEP_ROLLBACK: "rolling back",
  JOB_STEP_CONFIGURE_CACHES: "configuring caches",
  JOB_STEP_TEST_CLUSTER: "testing the cluster",
};

export function toolName(t: AgentTool | undefined): string {
  switch (t) {
    case "AGENT_TOOL_CODEX":
      return "Codex";
    case "AGENT_TOOL_GEMINI":
      return "Gemini";
    case "AGENT_TOOL_COPILOT":
      return "Copilot";
    case "AGENT_TOOL_AUGGIE":
      return "Auggie";
  }
  return "Claude Code";
}

/** What an instance uses, as far as that is known now. */
export function statsOf(i: Instance, rt: InstanceRuntime | undefined, unknown = false): InstanceRuntime["stats"] {
  return isRunning(i) && !unknown ? rt?.stats : undefined;
}

export type Activity = "working" | "waiting" | "question" | "idle" | "unknown";

export function activity(i: Instance, rt: InstanceRuntime | undefined, unknown: boolean): Activity {
  if (!isRunning(i)) return "idle";
  if (unknown) return "unknown";
  switch (rt?.agentActivity) {
    case "AGENT_ACTIVITY_WORKING":
      return "working";
    case "AGENT_ACTIVITY_WAITING":
      return "waiting";
    case "AGENT_ACTIVITY_WAITING_FOR_USER":
      return "question";
  }
  return "idle";
}

/** What agents are known to do, by instance. One that cannot be told keeps what
 * it was. */
export function knownActivities(was: Map<string, AgentActivity>, runtime: Record<string, InstanceRuntime>): Map<string, AgentActivity> {
  const out = new Map<string, AgentActivity>();
  for (const [key, { agentActivity: a }] of Object.entries(runtime)) {
    const now = a === "AGENT_ACTIVITY_UNKNOWN" || a === "AGENT_ACTIVITY_UNSPECIFIED" ? was.get(key) : a;
    if (now) out.set(key, now);
  }
  return out;
}

export function branchOf(i: Instance, rt: InstanceRuntime | undefined): string {
  if (rt?.currentBranch !== undefined) return rt.currentBranch;
  return i.lastBranch || i.branch || "";
}

export function backendName(b: BackendType): string {
  switch (b) {
    case "BACKEND_TYPE_CODER":
      return "Coder";
    case "BACKEND_TYPE_CODESPACES":
      return "Codespaces";
    case "BACKEND_TYPE_KUBERNETES":
      return "Kubernetes";
  }
  return "Dev Container";
}

/** The backend's id, as messages name it. */
export function backendId(b: BackendType): string {
  return b === "BACKEND_TYPE_UNSPECIFIED" ? "devcontainer" : b.replace("BACKEND_TYPE_", "").toLowerCase();
}

export const canClone = (b: BackendType) => b !== "BACKEND_TYPE_CODESPACES" && b !== "BACKEND_TYPE_CODER";
export const canRebuild = (b: BackendType) => b !== "BACKEND_TYPE_CODER";

export function clusterName(id: string | undefined, clusters: KubeClusterStatus[] | undefined): string {
  const c = clusters?.find((s) => s.cluster?.id === id)?.cluster;
  return c ? c.displayName || c.id : (id ?? "");
}

export function targetLabel(t: DeployTarget | undefined, clusters: KubeClusterStatus[] | undefined): string {
  if (t?.backend === "BACKEND_TYPE_KUBERNETES") return clusterName(t.kubeCluster, clusters);
  return backendName(t?.backend ?? "BACKEND_TYPE_DEVCONTAINER");
}

export const isTemplate = (remote: string) => remote.startsWith("file://");

export function shortId(id: string | undefined): string {
  return (id ?? "").slice(0, 12);
}

export const INSTANCE_COLORS = ["", "red", "orange", "yellow", "green", "cyan", "blue", "purple", "pink"] as const;

export function colorVar(c: string | undefined): string | undefined {
  return c && (INSTANCE_COLORS as readonly string[]).includes(c) ? `var(--c-${c})` : undefined;
}

export interface PrTag {
  label: string;
  tone: Tone;
  review?: { label: string; tone: Tone };
  checks?: { label: string; tone: Tone };
}

const signal = (s: string): Tone =>
  s === "PR_SIGNAL_GREEN" ? "success" : s === "PR_SIGNAL_RED" ? "danger" : s === "PR_SIGNAL_PURPLE" ? "merged" : "warning";

/** The automatic tag an untagged instance's branch gets from its PRs. */
export function prTag(i: Instance, pr: PrStatus | undefined): PrTag | undefined {
  if (i.tag || !pr || pr.openCount + pr.closedCount <= 0) return undefined;
  const n = pr.openCount > 0 ? pr.openCount : pr.closedCount;
  const tag: PrTag = { label: n > 1 ? `PRx${n}` : "PR", tone: signal(pr.prSignal) };
  if (pr.review === "PR_REVIEW_STATE_CHANGES_REQUESTED") tag.review = { label: "Rejected", tone: "danger" };
  else if (pr.review === "PR_REVIEW_STATE_APPROVED") tag.review = { label: "Accepted", tone: "success" };
  else if (pr.review === "PR_REVIEW_STATE_PENDING") tag.review = { label: "Pending", tone: "neutral" };
  if (pr.checksTotal > 0) {
    const tone: Tone = pr.checksSignal === "PR_SIGNAL_GREEN" ? "success" : pr.checksSignal === "PR_SIGNAL_RED" ? "danger" : "neutral";
    tag.checks = { label: `Checks ${pr.checksPassed}/${pr.checksTotal}`, tone };
  }
  return tag;
}

/** One PR of the automatic tag. */
export interface PrBadge {
  /** The PR; undefined for a daemon that tells only their sum, which this is. */
  ref?: PrRef;
  /** "PR" for the only one, its number among several. */
  label: string;
  tone: Tone;
  review?: PrReview;
  checks?: { label: string; tone: Tone };
}

export interface PrReview {
  state: "approved" | "changes" | "pending";
  word: string;
  tone: Tone;
}

export function prReview(r: PrReviewState | undefined): PrReview | undefined {
  if (r === "PR_REVIEW_STATE_APPROVED") return { state: "approved", word: "Approved", tone: "success" };
  if (r === "PR_REVIEW_STATE_CHANGES_REQUESTED") return { state: "changes", word: "Changes requested", tone: "danger" };
  if (r === "PR_REVIEW_STATE_PENDING") return { state: "pending", word: "Waiting for a review", tone: "neutral" };
  return undefined;
}

const checksOf = (passed: number, total: number, s: string): PrBadge["checks"] =>
  total > 0 ? { label: `${passed}/${total}`, tone: s === "PR_SIGNAL_GREEN" ? "success" : s === "PR_SIGNAL_RED" ? "danger" : "neutral" } : undefined;

/** The automatic tag, a badge for each PR: each has its own colour, review and
 * checks. */
export function prBadges(i: Instance, pr: PrStatus | undefined): PrBadge[] {
  const tag = prTag(i, pr);
  if (!tag || !pr) return [];
  const prs = pr.prs ?? [];
  // A daemon before PRs had their own status tells only the sum.
  if (prs.length === 0 || prs.some((p) => !p.signal || p.signal === "PR_SIGNAL_UNSPECIFIED")) {
    return [{ ref: prs.length === 1 ? prs[0] : undefined, label: tag.label, tone: tag.tone, review: prReview(pr.review), checks: checksOf(pr.checksPassed, pr.checksTotal, pr.checksSignal) }];
  }
  return prs.map((p) => ({
    ref: p,
    label: prs.length > 1 ? `#${p.number}` : "PR",
    tone: signal(p.signal),
    review: prReview(p.review),
    checks: checksOf(p.checksPassed ?? 0, p.checksTotal ?? 0, p.checksSignal ?? ""),
  }));
}

export function shipped(url: string, pr: PrStatus | undefined): boolean {
  return !!pr?.ships.some((s) => s.url === url && s.state === "PR_STATE_MERGED");
}

/** The agent that ships this fleet's PRs. */
export function shipTool(f: Fleet): string {
  if (f.settings?.claudeCodeMount) return "claude";
  return f.settings?.codexMount ? "codex" : "";
}

export function withWarnings(message: string, warnings: string[] | undefined): string {
  const tail = (warnings ?? []).map((w) => `⚠ ${w}`).join(" · ");
  if (!tail) return message;
  return message ? `${message} · ${tail}` : tail;
}

/** The fleet name a remote gives (internal/fleet/fleet_name_from_remote.go). */
export function nameFromRemote(remote: string): string {
  remote = remote.trim();
  if (isTemplate(remote)) return "";
  return (remote.replace(/\/+$/, "").split(/[/:]/).pop() ?? "").replace(/\.git$/, "");
}

export function memory(mb: number): string {
  return mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${Math.round(mb)} MB`;
}

export function cpu(milli: number): string {
  return milli >= 1000 ? `${(milli / 1000).toFixed(2)} cpu` : `${Math.round(milli)} mcpu`;
}

export function ago(iso: string | undefined, now = Date.now()): string {
  if (!iso) return "";
  const s = Math.max(0, Math.round((now - Date.parse(iso)) / 1000));
  if (Number.isNaN(s)) return "";
  if (s < 45) return "just now";
  if (s < 3600) return `${Math.max(1, Math.round(s / 60))}m ago`;
  if (s < 86400) return `${Math.round(s / 3600)}h ago`;
  return `${Math.round(s / 86400)}d ago`;
}

export function duration(fromIso: string | undefined, toIso?: string): string {
  if (!fromIso) return "";
  const ms = (toIso ? Date.parse(toIso) : Date.now()) - Date.parse(fromIso);
  if (!(ms >= 0)) return "";
  const s = Math.floor(ms / 1000);
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m ${s % 60}s`;
  return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
}

/** A size the way the daemon's other clients write it. */
export function bytes(n: number): string {
  if (n < 1024) return `${n} B`;
  let v = n;
  for (const u of ["KiB", "MiB", "GiB"]) {
    v /= 1024;
    if (v < 1024) return `${v.toFixed(1)} ${u}`;
  }
  return `${(v / 1024).toFixed(1)} TiB`;
}
