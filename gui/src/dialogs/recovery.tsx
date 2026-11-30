import { TriangleAlert } from "lucide-react";
import { deleteInstance, runRebuild, startInstance } from "../actions/instances";
import { openLocal, openLogs, openSettings } from "../dock/open";
import { isFailed, isStopped, refKey, type Ref } from "../lib/instance";
import { CLASS_HINTS, kubeFix, kubeWhat, retryable, type KubeError } from "../lib/kube";
import { clusterName } from "../lib/instance";
import { currentInstance, data } from "../store/data";
import { notify } from "../store/ui";
import { focusCluster } from "../store/focus";
import { Button } from "../ui/basic";
import { Dialog } from "../ui/overlay";

/** Why a Kubernetes instance failed, and the ways on. */
export function KubeRecoveryDialog({ r, error, focus, cluster, onClose }: { r: Ref; error: KubeError; focus?: "retry"; cluster?: string; onClose: () => void }) {
  const i = currentInstance(r);
  const id = cluster ?? i?.kubeCluster ?? "";
  const clusters = data().clusters;
  const name = clusterName(id, clusters);
  const refused = !r.instance;
  const fix = id ? kubeFix(error) : undefined;
  const openFix = () => {
    onClose();
    if (!clusters?.some((c) => c.cluster?.id === id)) return notify("error", "That cluster connection is gone; Settings → Kubernetes lists the others");
    focusCluster(id, fix?.field ?? "");
    openSettings("kubernetes");
  };
  const act = (fn: () => void) => () => {
    onClose();
    fn();
  };
  return (
    <Dialog
      title={`${refused ? `A new instance in ${r.fleet}` : refKey(r)} ${kubeWhat(error, refused)}`}
      subtitle={`Kubernetes · ${name}`}
      icon={<TriangleAlert size={18} />}
      tone="danger"
      onClose={onClose}
      footer={
        <>
          {!refused && <Button variant="danger" onClick={act(() => void deleteInstance(r))}>Destroy instance</Button>}
          <div className="spacer" />
          {!refused && i && (
            <Button onClick={act(() => (currentInstance(r) ? void openLogs(r) : notify("error", `Instance ${refKey(r)} is gone`)))}>{isFailed(i) ? "View the creation log" : "View logs"}</Button>
          )}
          {i && isStopped(i) && (
            <Button onClick={act(() => (isStopped(currentInstance(r)) ? void startInstance(r) : notify("warning", `Instance ${refKey(r)} is not stopped any more`)))}>Start anyway</Button>
          )}
          {i && retryable(i) && (
            <Button variant={fix ? "default" : "primary"} data-autofocus={focus === "retry" ? "" : undefined} onClick={act(() => (isFailed(currentInstance(r)) ? void runRebuild(r) : notify("warning", `Instance ${refKey(r)} is not failed any more`)))}>
              Retry (rebuild)
            </Button>
          )}
          {fix && <Button variant="primary" data-autofocus={focus !== "retry" ? "" : undefined} onClick={openFix}>{fix.label}</Button>}
          <Button variant="ghost" data-autofocus={fix || (i && retryable(i)) ? undefined : ""} onClick={onClose}>Close</Button>
        </>
      }
    >
      <p className="selectable prose">{error.detail}</p>
      {CLASS_HINTS[error.cls] && <p className="muted">{CLASS_HINTS[error.cls]}</p>}
      <p className="faint mono selectable">{error.code}</p>
    </Dialog>
  );
}

export function CodespacesDialog({ kind, onClose }: { kind: "auth_scope" | "machine" | "limit"; onClose: () => void }) {
  const cancel = () => {
    if (kind === "auth_scope") notify("warning", "Auth cancelled — codespace creation requires the codespace scope");
    onClose();
  };
  const go = () => {
    onClose();
    if (kind === "auth_scope") {
      notify("info", "Launching GitHub auth...");
      openLocal("gh-auth", "GitHub login");
    } else if (kind === "machine") {
      notify("info", "Set the Machine field, then retry instance creation");
      openSettings("codespaces");
    }
  };
  const t = {
    auth_scope: { title: "GitHub auth required", body: 'GitHub CLI authentication with the "codespace" scope is required.', cmd: "gh auth login -h github.com -s codespace", go: "Authenticate" },
    machine: { title: "Machine type required", body: "GitHub Codespaces requires a machine type but none is configured. Set one in Settings.", cmd: "", go: "Open Settings" },
    limit: { title: "Codespace limit reached", body: "You have started the maximum number of Codespaces. Please stop some before creating a new instance, or use a different instance backend.", cmd: "", go: "" },
  }[kind];
  return (
    <Dialog
      title={t.title}
      size="sm"
      icon={<TriangleAlert size={18} />}
      onClose={cancel}
      onSubmit={go}
      footer={
        <>
          <Button variant={t.go ? "ghost" : "primary"} onClick={cancel}>{t.go ? "Cancel" : "Dismiss"}</Button>
          {t.go && <Button variant="primary" data-autofocus onClick={go}>{t.go}</Button>}
        </>
      }
    >
      <p>{t.body}</p>
      {t.cmd && <pre className="code selectable">{t.cmd}</pre>}
    </Dialog>
  );
}
