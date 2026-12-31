// Instance actions, with the TUI's gates and messages.
import { bridge, BridgeError, errorText, rpc, type RpcOptions } from "../api/client";
import type { Fleet, Instance, InstanceStatus, PrRef } from "../api/proto.gen";
import { closePanels, openPanel, type OpenOptions } from "../dock/dock";
import { openEditorPanel, openLogs, openShell } from "../dock/open";
import { EditorConsentDialog } from "../dialogs/editor";
import { CloneDialog, EditInstanceDialog, NewInstanceDialog, TagDialog } from "../dialogs/instance";
import { CodespacesDialog, KubeRecoveryDialog } from "../dialogs/recovery";
import { NewSessionDialog } from "../dialogs/session";
import { PortForwardDialog } from "../dialogs/ports";
import { backendId, backendName, canClone, canRebuild, displayName, isBusy, isFailed, isRunning, isStopped, refKey, shipTool, shortId, STATUS, withWarnings, type Ref } from "../lib/instance";
import { podRecoveryError, recoveryError, retryable, retryRecord, type KubeError } from "../lib/kube";
import { groupLabel, rootSession, shipGroup } from "../lib/sessions";
import { clearOptimistic, currentInstance, data, markOptimistic, onSwitch, useData } from "../store/data";
import { startJob } from "../store/jobs";
import { attempt, hasDialog, notify, openDialog, ui } from "../store/ui";
import { choose, confirm } from "../ui/overlay";
import { createSession, groupsOf, openInstanceShell, openSessionGroup } from "./sessions";
import { patchFleet } from "./settings";
import { ensureTmux } from "../term/tmux";

const gone = (r: Ref) => notify("error", `Instance ${refKey(r)} not found`);

function found(r: Ref): Instance | undefined {
  const i = currentInstance(r);
  if (!i) gone(r);
  return i;
}

// ---- lifecycle -------------------------------------------------------------------

async function run(r: Ref, method: "StartInstance" | "StopInstance" | "RebuildInstance", status: InstanceStatus, title: string, done: string): Promise<void> {
  markOptimistic(r, status);
  const job = startJob(method, { fleet: r.fleet, instance: r.instance }, title, r);
  try {
    const res = await job.done;
    notify(res.warnings.length ? "warning" : "success", withWarnings(done, res.warnings));
  } catch (e) {
    notify("error", `Error: ${errorText(e)}`);
  } finally {
    clearOptimistic(r);
  }
}

export const startInstance = (r: Ref) => run(r, "StartInstance", "INSTANCE_STATUS_STARTING", `Start ${refKey(r)}`, `Started ${refKey(r)}`);
export const stopInstance = (r: Ref) => run(r, "StopInstance", "INSTANCE_STATUS_STOPPING", `Stop ${refKey(r)}`, `Stopped ${refKey(r)}`);
export const runRebuild = (r: Ref) => run(r, "RebuildInstance", "INSTANCE_STATUS_REBUILDING", `Rebuild ${refKey(r)}`, `Rebuilt ${refKey(r)}`);

export function toggleInstance(r: Ref): void {
  const i = found(r);
  if (!i) return;
  if (isBusy(i)) return notify("warning", `Instance ${refKey(r)} is ${STATUS[i.status].word}`);
  if (isRunning(i)) return void stopInstance(r);
  if (isStopped(i)) return void startInstance(r);
  notify("warning", `Instance ${refKey(r)} is failed and cannot be toggled`);
}

export async function deleteInstance(r: Ref): Promise<void> {
  if (!(await confirm({ title: "Delete instance", body: `Remove ${refKey(r)}? This will stop the container and delete the workspace.`, confirm: "Delete", danger: true }))) return;
  if (!currentInstance(r)) return;
  await destroy(r);
}

/** Deletes several instances after one question. */
export async function deleteInstances(refs: Ref[]): Promise<void> {
  if (refs.length === 1) return deleteInstance(refs[0]!);
  const ok = await confirm({
    title: `Delete ${refs.length} instances`,
    body: `${refs.map(refKey).join("\n")}\n\nThis will stop their containers and delete their workspaces.`,
    confirm: `Delete ${refs.length}`,
    danger: true,
  });
  if (ok) await Promise.all(refs.filter((r) => currentInstance(r)).map(destroy));
}

async function destroy(r: Ref): Promise<void> {
  markOptimistic(r, "INSTANCE_STATUS_DELETING");
  void bridge().call("forward.removeAll", r).catch(() => undefined);
  closePanels((kind, p) => ["group", "desktop", "shell", "logs", "editor"].includes(kind) && p["fleet"] === r.fleet && p["instance"] === r.instance);
  try {
    const res = await startJob("DestroyInstance", { fleet: r.fleet, instance: r.instance }, `Delete ${refKey(r)}`, r).done;
    notify(res.warnings.length ? "warning" : "success", withWarnings(`Removed ${refKey(r)}`, res.warnings));
  } catch (e) {
    notify("error", `Error: ${errorText(e)}`);
  } finally {
    clearOptimistic(r);
  }
}

export async function rebuildInstance(r: Ref): Promise<void> {
  const i = found(r);
  if (!i) return;
  if (!canRebuild(i.backend)) return notify("warning", `Rebuild not supported by ${backendId(i.backend)} backend`);
  if (isBusy(i)) return notify("warning", `Instance ${refKey(r)} is ${STATUS[i.status].word}`);
  if (retryable(i)) return openRecovery(r, recoveryError(i)!, "retry");
  const retry = retryRecord(i);
  if (!i.containerId && !retry) return notify("warning", "Instance has not finished provisioning; nothing to rebuild yet");
  let body = retry
    ? `Retry the create of ${refKey(r)}? What the failed create left on the cluster is deleted, and the instance is created again from its checkout.`
    : `Rebuild ${refKey(r)}? This recreates the container from its devcontainer config. Your workspace — the git checkout and any uncommitted changes — is preserved.`;
  if (!retry && data().runtime[refKey(r)]?.desktops?.length) {
    body += "\n\nRebuilding ends all desktop sessions on this instance. Save your work to the workspace first.";
  }
  if (await confirm({ title: "Rebuild instance", body, confirm: retry ? "Retry" : "Rebuild" })) await runRebuild(r);
}

export function cloneInstance(r: Ref): void {
  const i = found(r);
  if (!i) return;
  if (!canClone(i.backend)) return notify("warning", `Clone not supported by ${backendId(i.backend)} backend`);
  if (!i.containerId) return notify("warning", "Instance has not finished provisioning; nothing to clone yet");
  openDialog((close) => <CloneDialog source={r} onClose={close} />);
}

export const tagInstance = (r: Ref) => void (found(r) && openDialog((close) => <TagDialog r={r} onClose={close} />));
export const editInstance = (r: Ref) => void (found(r) && openDialog((close) => <EditInstanceDialog r={r} onClose={close} />));

export async function setColor(r: Ref, color: string): Promise<void> {
  await attempt(async () => {
    await rpc("SetInstanceMetadata", { fleet: r.fleet, instance: r.instance, color });
    notify("success", `Updated ${refKey(r)}`);
  });
}

// ---- create ------------------------------------------------------------------------

/** Instances whose end is reported: those created from here, and those already
 * on the way when this client connected. */
const creating = new Set<string>();
let first = true;

export function trackCreating(r: Ref): void {
  creating.add(refKey(r));
}

onSwitch(() => {
  creating.clear();
  first = true;
});

/** Reports tracked instances that came up or failed. Runs on every state. */
export function reportCreated(): void {
  const state = data().state;
  if (!state) return;
  for (const f of Object.values(state.fleets)) {
    for (const i of f.instances) {
      const r = { fleet: f.name, instance: i.name };
      const key = refKey(r);
      if (i.status === "INSTANCE_STATUS_CREATING" || i.status === "INSTANCE_STATUS_CLONING") {
        if (first) creating.add(key);
      } else if (creating.delete(key)) {
        if (isRunning(i)) {
          if (i.warnings.length) notify("warning", `Instance ${key} is running — ${i.warnings[0]!.split("\n")[0]} (see its logs for details)`);
          else notify("success", `Instance ${key} is running (container: ${shortId(i.containerId)})`);
        } else if (isFailed(i)) createFailed(r, i);
      }
    }
  }
  first = false;
}

function createFailed(r: Ref, i: Instance): void {
  const error = i.error ?? "";
  if (i.backend === "BACKEND_TYPE_CODESPACES") {
    for (const kind of ["auth_scope", "machine", "limit"] as const) {
      if (error.startsWith(`codespaces:${kind}:`)) return void openDialog((close) => <CodespacesDialog kind={kind} onClose={close} />);
    }
  }
  const kube = recoveryError(i);
  if (kube && !hasDialog()) return openRecovery(r, kube);
  notify("error", `Failed to create ${refKey(r)}: ${error}`);
}

/** Starts a create or a clone; it is over once the daemon accepted it. */
export async function createInstance(r: Ref, o: { backend: Instance["backend"]; cluster: string; branch: string; color: string; remote: string; label: string }): Promise<boolean> {
  trackCreating(r);
  const job = startJob(
    "CreateInstance",
    {
      fleet: r.fleet, instance: r.instance, backend: o.backend, kubeCluster: o.cluster, rememberDefault: true,
      ...(o.remote ? { remote: o.remote } : {}), ...(o.branch ? { branch: o.branch } : {}),
    },
    `Create ${refKey(r)}`,
    r,
  );
  notify("info", `Creating ${refKey(r)} (${o.label})...`);
  try {
    await job.started;
  } catch (e) {
    creating.delete(refKey(r));
    refused(r, o.cluster, e);
    return false;
  }
  if (o.color) {
    await rpc("SetInstanceMetadata", { fleet: r.fleet, instance: r.instance, color: o.color }).catch((e: unknown) => notify("warning", `Could not set the color: ${errorText(e)}`));
  }
  return true;
}

function refused(r: Ref, cluster: string, e: unknown): void {
  const kube = cluster && !hasDialog() ? parse(errorText(e)) : undefined;
  if (kube) return openRecovery({ fleet: r.fleet, instance: "" }, kube, undefined, cluster);
  notify("error", `Failed to create ${refKey(r)}: ${errorText(e)}`);
}

function parse(message: string): KubeError | undefined {
  return recoveryError({ backend: "BACKEND_TYPE_KUBERNETES", status: "INSTANCE_STATUS_FAILED", error: message } as Instance);
}

export async function runClone(source: Ref, dest: string): Promise<void> {
  const r = { fleet: source.fleet, instance: dest };
  trackCreating(r);
  notify("info", `Cloning ${refKey(source)} -> ${dest}...`);
  try {
    await startJob("CloneInstance", { fleet: source.fleet, sourceInstance: source.instance, newInstance: dest }, `Clone ${refKey(source)} to ${dest}`, r).started;
  } catch (e) {
    creating.delete(refKey(r));
    notify("error", `Failed to create ${refKey(r)}: ${errorText(e)}`);
  }
}

/** Asks for a new instance of a fleet. */
export async function newInstance(fleet: string): Promise<void> {
  const f = data().state?.fleets[fleet];
  if (!f) return notify("warning", "No fleet selected");
  try {
    const targets = await rpc("ListDeployTargets", { fleet });
    const available = targets.targets.filter((t) => t.available && t.target && t.target.backend !== "BACKEND_TYPE_UNSPECIFIED");
    if (!available.length) return notify("error", `No deploy targets available – install devcontainer or coder CLI${data().conn?.remote ? " where fleetd runs" : ""}`);
    openDialog((close) => <NewInstanceDialog fleet={f} targets={targets} onClose={close} />);
  } catch (e) {
    notify("error", `Could not list deploy targets: ${errorText(e)}`);
  }
}

// ---- open --------------------------------------------------------------------------

/** What opening an instance does: its shell, or why it has none. */
/** The error the recovery dialog explains when the instance is opened. */
export const needsRecovery = (r: Ref, i: Instance): KubeError | undefined => recoveryError(i) ?? podRecoveryError(i, data().runtime[refKey(r)]);

export function openInstance(r: Ref, opts?: OpenOptions): void {
  const i = found(r);
  if (!i) return;
  const kube = needsRecovery(r, i);
  if (kube) return openRecovery(r, kube);
  openInstanceShell(r, opts);
}

export function openRecovery(r: Ref, error: KubeError, focus?: "retry", cluster?: string): void {
  openDialog((close) => <KubeRecoveryDialog r={r} error={error} focus={focus} cluster={cluster} onClose={close} />);
}

export function newSession(r: Ref, at?: OpenOptions): void {
  const i = found(r);
  if (!i) return;
  if (!isRunning(i)) return notify("warning", "Instance must be running to create sessions");
  openDialog((close) => <NewSessionDialog r={r} at={at} onClose={close} />);
}

/** A session with a name of its own, at once. */
export async function quickSession(r: Ref, preset?: string): Promise<void> {
  const p = data().state?.fleets[r.fleet]?.settings?.layoutPresets.find((x) => x.name === preset);
  const gid = await attempt(() => createSession(r, "", p), "Failed to create session: ");
  if (gid) openPanel("group", { ...ref(r), group: gid, grouped: true }, `${gid} · ${r.instance}`);
}

const ref = (r: Ref): Ref => ({ fleet: r.fleet, instance: r.instance });

export function plainShell(r: Ref): void {
  if (!isRunning(found(r))) return notify("warning", "Instance must be running to open a shell");
  openShell(r);
}

export const showLogs = (r: Ref) => void openLogs(r);

/** Opens VS Code on the instance in a panel. A promise as it always was, for
 * plugins that wait for it. */
export async function openEditor(r: Ref): Promise<void> {
  if (!isRunning(found(r))) return notify("warning", "Instance must be running to open VS Code");
  openEditorPanel(r);
}

/** Opens the instance in the desktop's VS Code, as the TUI does. */
export async function openDesktopEditor(r: Ref): Promise<void> {
  const i = found(r);
  if (!i) return;
  notify("info", `Opening VS Code for ${displayName(i)}…`);
  try {
    const plan = await bridge().call<EditorPlan>("editor.open", { ...ref(r), allowInclude: false });
    if (plan.needsInclude) return void openDialog((close) => <EditorConsentDialog r={ref(r)} plan={plan} onClose={close} />);
    notify("success", `Opened VS Code for ${displayName(i)}`);
  } catch (e) {
    notify("error", `VS Code error: ${errorText(e)}`);
  }
}

export interface EditorPlan {
  remoteSsh: boolean;
  needsInclude: boolean;
  includeLine: string;
  hostPattern: string;
  proxy: string;
  manual: string;
}

export async function openTerminal(r: Ref): Promise<void> {
  const i = found(r);
  if (!i) return;
  try {
    await bridge().call("terminal.external", ref(r));
    notify("success", `Opened terminal for ${displayName(i)}`);
  } catch (e) {
    notify("error", `Could not open terminal: ${errorText(e)}`);
  }
}

export function openBrowser(r: Ref): Promise<void> {
  return openBrowserAt(r);
}

/** A published port can change owners and a temporary forward can end
 * while planning the launch or asking to switch browser profiles. */
export async function openBrowserAt(r: Ref, targetPort?: number, target?: { version: RpcOptions["target"]; forwardedFrom?: number; active(): boolean }): Promise<void> {
  const i = found(r);
  if (!i) return;
  if (!isRunning(i)) return notify("warning", "Instance must be running to open browser");
  try {
    const plan = await bridge().call<{ choose: boolean; switch: boolean; autoSwitch: boolean; initialUrl: string }>("browser.plan", ref(r));
    if (target && !target.active()) return;
    if (plan.choose && targetPort === undefined) {
      const prefer = await choose({
        title: "Choose browser start page",
        subtitle: "This project configures both a Fleet Launch landing page and an initialUrl. Which should the browser open? Selection will be saved to fleet settings.",
        items: [
          { value: true, label: "Fleet Launch", detail: "The project's landing page" },
          { value: false, label: "Initial URL", detail: plan.initialUrl },
        ],
      });
      if (prefer === undefined || !(await patchFleet(r.fleet, { preferFleetLaunch: prefer }))) return;
    }
    let replace = false;
    if (plan.switch) {
      replace = plan.autoSwitch || (await confirm({
        title: "Switch browser",
        body: `Another browser is running. Switch it to ${refKey(r)}?\n\nFor two at once: Settings → Browser → Multiple Browsers (separate profiles per instance).`,
        confirm: "Switch",
      }));
      if (!replace) return;
    }
    if (target && !target.active()) return;
    notify("info", replace ? `Switching browser to ${refKey(r)}...` : `Starting browser proxy for ${refKey(r)}...`);
    const { port } = await bridge().call<{ port: number }>("browser.open", {
      ...ref(r), replace, targetPort, forwardedFrom: target?.forwardedFrom, target: target?.version,
    });
    notify("success", `Browser opened (proxy on localhost:${port})`);
  } catch (e) {
    notify("error", `Browser proxy error: ${errorText(e)}`);
  }
}

export function portForward(r: Ref): void {
  const i = found(r);
  if (!i) return;
  if (!isRunning(i)) return notify("warning", `Instance must be running to port-forward (status: ${STATUS[i.status].word})`);
  openDialog((close) => <PortForwardDialog r={ref(r)} onClose={close} />);
}

// ---- pull requests -------------------------------------------------------------------

async function pickPr(title: string, prs: PrRef[]): Promise<PrRef | undefined> {
  if (prs.length < 2) return prs[0];
  return choose({ title, items: prs.map((p) => ({ value: p, label: `#${p.number}  ${p.title}`, detail: p.url })) });
}

export async function openPr(r: Ref, only?: PrRef): Promise<void> {
  const pr = only ?? (await pickPr("Open which PR?", data().runtime[refKey(r)]?.prStatus?.prs ?? []));
  if (!pr) return;
  notify("info", `Opening PR #${pr.number}…`);
  await attempt(() => bridge().call("url.open", { url: pr.url }));
}

export async function shipPr(r: Ref, only?: PrRef): Promise<void> {
  const i = found(r);
  const f = data().state?.fleets[r.fleet];
  if (!i || !f) return;
  const tool = shipTool(f);
  if (!tool) return notify("warning", "Shipping needs Claude Code or Codex: enable one for this fleet (its settings → Agents)");
  const status = data().runtime[refKey(r)]?.prStatus;
  if (!status || status.openCount === 0) return notify("warning", "Nothing to ship: the PR is closed or merged");
  const pr = only ?? (await pickPr("Ship which PR?", status.prs));
  if (!pr) return;
  if (!isRunning(currentInstance(r))) return notify("warning", "Instance must be running to ship");
  const groups = groupsOf(r);
  const busy = groups.find((g) => !g.dead && g.shipUrl === pr.url);
  if (busy) {
    notify("info", `PR #${pr.number} is already shipping in ${groupLabel(busy)}`);
    return openSessionGroup(r, busy);
  }
  const gid = shipGroup(groups);
  notify("info", `Shipping PR #${pr.number}…`);
  try {
    await ensureTmux(r);
    await bridge().call("session.ship", { ...ref(r), session: rootSession(r.instance, gid), url: pr.url, tool });
    notify("success", `Shipping PR #${pr.number} in session ${gid}`);
  } catch (e) {
    notify("error", `Failed to ship PR #${pr.number}: ${errorText(e)}`);
  }
}

// ---- copying ---------------------------------------------------------------------------

/** Copies files of this machine into an instance, where its shells start. */
export async function copyIn(r: Ref, paths: string[], into = ""): Promise<string[]> {
  const out: string[] = [];
  for (const path of paths) {
    const name = path.split(/[\\/]/).filter(Boolean).pop() ?? path;
    notify("info", `Copying ${name} -> ${refKey(r)}...`);
    try {
      const res = await bridge().call<{ path: string }>("copy.run", { src: { path }, dst: { ...ref(r), path: into || "./" } });
      out.push(res.path);
      notify("success", `Copied ${name} -> ${refKey(r)}:${res.path}`);
    } catch (e) {
      notify("error", `Copy of ${name} failed: ${errorText(e)}`);
    }
  }
  return out;
}

export async function copyBetween(src: Ref & { path: string }, dst: Ref & { path: string }): Promise<void> {
  await attempt(async () => {
    const res = await bridge().call<{ path: string }>("copy.run", { src, dst });
    notify("success", `Copied ${src.path} -> ${dst.instance ? `${refKey(dst)}:` : ""}${res.path}`);
  }, `Copy of ${src.path} failed: `);
}

// ---- fleets ------------------------------------------------------------------------------

export async function deleteFleet(f: Fleet): Promise<void> {
  const n = f.instances.length;
  const ok = await confirm({
    title: "Delete fleet",
    body: `Remove fleet ${f.name} and all ${n} instance(s)? This will stop all containers and delete all workspaces.`,
    confirm: "Delete",
    danger: true,
  });
  if (!ok) return;
  if (n > 0) {
    const sure = await confirm({
      title: "Warning",
      body: (
        <>
          <p>
            You are about to destroy fleet {f.name} with {n} running instance(s).{"\n"}All containers will be stopped and all workspace data will be permanently deleted.
          </p>
          <p className="field-error">This action cannot be undone.</p>
        </>
      ),
      confirm: "Destroy",
      danger: true,
    });
    if (!sure) return;
  }
  const hide = (on: boolean) =>
    useData.setState((s) => {
      const { [f.name]: _was, ...rest } = s.hiddenFleets;
      return { hiddenFleets: on ? { ...rest, [f.name]: true as const } : rest };
    });
  if (n === 0) {
    hide(true);
    notify("info", `Removing fleet ${f.name}…`);
  }
  for (const i of f.instances) {
    const r = { fleet: f.name, instance: i.name };
    markOptimistic(r, "INSTANCE_STATUS_DELETING");
    void bridge().call("forward.removeAll", r).catch(() => undefined);
  }
  closePanels((_kind, p) => p["fleet"] === f.name);
  try {
    const res = await startJob("DestroyInstance", { fleet: f.name, destroyFleet: true }, `Delete fleet ${f.name}`, { fleet: f.name, instance: "" }).done;
    notify(res.warnings.length ? "warning" : "success", withWarnings(`Removed fleet ${f.name}`, res.warnings));
  } catch (e) {
    notify("error", `Error: ${errorText(e)}`);
  } finally {
    setTimeout(() => hide(false), 1500);
    for (const i of f.instances) clearOptimistic({ fleet: f.name, instance: i.name });
  }
}

/** Reloads the daemon's state and config. */
export async function refresh(): Promise<void> {
  await attempt(async () => {
    const [state] = await Promise.all([rpc("GetState"), bridge().call("config.reload")]);
    if (state.state) useData.setState({ state: state.state });
    notify("success", "Refreshed");
  }, "Error: ");
}

export const isUnimplemented = (e: unknown) => e instanceof BridgeError && e.code === "Unimplemented";
export { backendName };
export const activeSelection = () => ui().selection;
