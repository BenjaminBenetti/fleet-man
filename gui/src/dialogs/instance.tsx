import { Box, Cloud, Container, Ship } from "lucide-react";
import { useState } from "react";
import { bridge, errorText, rpc } from "../api/client";
import type { BackendType, DeployTarget, Fleet, KubeClusterStatus, ListDeployTargetsReply } from "../api/proto.gen";
import { createInstance, runClone } from "../actions/instances";
import { backendName, branchOf, colorVar, displayName, INSTANCE_COLORS, isTemplate, refKey, targetLabel, type Ref } from "../lib/instance";
import { currentInstance, data, useData, useFleet, useInstance, useRuntime } from "../store/data";
import { notify } from "../store/ui";
import { Badge, Button, Callout, cx, Field, Input, KeyValue } from "../ui/basic";
import { Dialog } from "../ui/overlay";

export async function problemWith(kind: string, value: string): Promise<string> {
  return (await bridge().call<{ error: string }>("validate", { kind, value })).error;
}

export function ColorPicker({ value, onChange }: { value: string; onChange: (c: string) => void }) {
  return (
    <div className="colors" role="radiogroup">
      {INSTANCE_COLORS.map((c) => (
        <button key={c || "none"} type="button" role="radio" aria-checked={value === c} data-tip={c || "default"} className={cx("swatch", value === c && "is-on")} style={{ "--swatch": colorVar(c) ?? "var(--text)" } as React.CSSProperties} onClick={() => onChange(c)} />
      ))}
    </div>
  );
}

export function BackendIcon({ backend, size = 14 }: { backend: BackendType; size?: number }) {
  switch (backend) {
    case "BACKEND_TYPE_KUBERNETES":
      return <Ship size={size} />;
    case "BACKEND_TYPE_CODER":
      return <Box size={size} />;
    case "BACKEND_TYPE_CODESPACES":
      return <Cloud size={size} />;
  }
  return <Container size={size} />;
}

export function ClusterBadge({ status }: { status: KubeClusterStatus | undefined }) {
  switch (status?.state) {
    case "KUBE_CLUSTER_STATE_READY":
      return <Badge tone="success">ready</Badge>;
    case "KUBE_CLUSTER_STATE_LIMITED":
      return <Badge tone="warning" title={status.message}>{status.message || "limited"}</Badge>;
    case undefined:
    case "KUBE_CLUSTER_STATE_CHECKING":
    case "KUBE_CLUSTER_STATE_UNSPECIFIED":
      return <Badge>checking…</Badge>;
  }
  return <Badge tone="danger" title={status?.message}>{stateWords(status!.state)}</Badge>;
}

export const stateWords = (s: string) => s.replace("KUBE_CLUSTER_STATE_", "").toLowerCase().replaceAll("_", " ");

/** What shared Buildkit does on a cluster the fleet deploys to. */
export function buildkitNote(st: KubeClusterStatus | undefined): string {
  const c = st?.cluster;
  if (!c) return "";
  const name = c.displayName || c.id;
  if (c.allowSharedBuildkit === false) return `${name}: Allow shared Buildkit is off there; instances there build without it`;
  const caps = st.capabilities;
  if (caps && !caps.buildkitAdmitted && caps.buildkitReason) return `${name}: shared Buildkit unavailable: the namespace's admission denies its pod (use a sysbox runtime class)`;
  if (!caps?.localCluster) return `${name}: shared Buildkit will run in the namespace`;
  return "";
}

const same = (a: DeployTarget | undefined, b: DeployTarget | undefined) => a?.backend === b?.backend && (a?.kubeCluster ?? "") === (b?.kubeCluster ?? "");

export function NewInstanceDialog({ fleet, targets, onClose }: { fleet: Fleet; targets: ListDeployTargetsReply; onClose: () => void }) {
  const clusters = useData((s) => s.clusters);
  const options = targets.targets.filter((t) => t.target && t.target.backend !== "BACKEND_TYPE_UNSPECIFIED");
  const available = options.filter((t) => t.available);
  const [name, setName] = useState("");
  const [branch, setBranch] = useState("");
  const [color, setColor] = useState("");
  const [target, setTarget] = useState(() => (available.find((t) => same(t.target, targets.defaultTarget)) ?? available[0])?.target);
  const [problem, setProblem] = useState("");
  const template = isTemplate(fleet.remote);
  const picked = options.find((t) => same(t.target, target));
  const cluster = clusters?.find((c) => c.cluster?.id === target?.kubeCluster);
  const note = target?.backend === "BACKEND_TYPE_KUBERNETES" && fleet.settings?.buildkitServer ? buildkitNote(cluster) : "";
  const submit = async () => {
    const n = name.trim();
    if (!n) return setProblem("Name cannot be empty");
    const p = await problemWith("instanceName", n);
    if (p) return setProblem(p);
    if (!data().state?.fleets[fleet.name]) return setProblem(`Fleet ${fleet.name} not found`);
    if (currentInstance({ fleet: fleet.name, instance: n })) return setProblem(`Instance ${fleet.name}/${n} already exists`);
    onClose();
    const t = target ?? { backend: "BACKEND_TYPE_DEVCONTAINER" as const, kubeCluster: "" };
    await createInstance(
      { fleet: fleet.name, instance: n },
      { backend: t.backend, cluster: t.kubeCluster, branch: template ? "" : branch.trim(), color, remote: fleet.remote, label: targetLabel(t, clusters) },
    );
  };
  return (
    <Dialog
      title="New instance"
      subtitle={`In ${fleet.name}`}
      onClose={onClose}
      onSubmit={() => void submit()}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" onClick={() => void submit()}>Create</Button>
        </>
      }
    >
      <Field label="Name" error={problem}>
        <Input data-autofocus placeholder="instance-name" maxLength={64} value={name} onValue={(v) => (setName(v), setProblem(""))} />
      </Field>
      <Field label="Branch" hint={template ? "The template dir is copied as it is" : undefined}>
        <Input placeholder={template ? "n/a (template dir is copied as-is)" : "default branch"} maxLength={128} value={branch} disabled={template} onValue={setBranch} />
      </Field>
      <Field label="Color">
        <ColorPicker value={color} onChange={setColor} />
      </Field>
      <Field label="Deploy to">
        <div className="targets" role="radiogroup">
          {options.map((o) => {
            const t = o.target!;
            const kube = t.backend === "BACKEND_TYPE_KUBERNETES";
            if (!o.available && !kube) return null;
            return (
              <button key={`${t.backend}/${t.kubeCluster}`} type="button" role="radio" aria-checked={same(t, target)} disabled={!o.available} className={cx("target", same(t, target) && "is-on")} onClick={() => setTarget(t)}>
                <BackendIcon backend={t.backend} size={16} />
                <span className="grow">
                  <span className="truncate">{targetLabel(t, clusters)}</span>
                  {!o.available && <small className="field-error">{o.reason}</small>}
                </span>
                {kube && o.available && <ClusterBadge status={clusters?.find((c) => c.cluster?.id === t.kubeCluster)} />}
              </button>
            );
          })}
        </div>
      </Field>
      {note && <Callout tone="warning">{note}</Callout>}
      {picked?.warnings.map((w) => (
        <Callout key={w} tone="warning">{w}</Callout>
      ))}
    </Dialog>
  );
}

export function EditInstanceDialog({ r, onClose }: { r: Ref; onClose: () => void }) {
  const i = useInstance(r);
  const rt = useRuntime(r);
  const fleet = useFleet(r.fleet);
  const clusters = useData((s) => s.clusters);
  const [name, setName] = useState(i ? displayName(i) : r.instance);
  const [color, setColor] = useState(i?.color ?? "");
  const [problem, setProblem] = useState("");
  const submit = async () => {
    if (!data().state?.fleets[r.fleet]) return setProblem(`Fleet ${r.fleet} not found`);
    if (!currentInstance(r)) return setProblem(`Instance ${refKey(r)} not found`);
    const n = name.trim();
    if (!n) return setProblem("Name cannot be empty");
    const p = await problemWith("displayName", n);
    if (p) return setProblem(p);
    try {
      await rpc("SetInstanceMetadata", { fleet: r.fleet, instance: r.instance, displayName: n, color });
      notify("success", `Updated ${refKey(r)}`);
      onClose();
    } catch (e) {
      setProblem(errorText(e));
    }
  };
  const template = isTemplate(fleet?.remote ?? "");
  const missing = i?.backend === "BACKEND_TYPE_KUBERNETES" && clusters && !clusters.some((c) => c.cluster?.id === i.kubeCluster);
  return (
    <Dialog
      title="Edit instance"
      subtitle={refKey(r)}
      size="sm"
      onClose={onClose}
      onSubmit={() => void submit()}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" onClick={() => void submit()}>Save</Button>
        </>
      }
    >
      <Field label="Display name" hint="The name shown; the instance keeps its own." error={problem}>
        <Input data-autofocus maxLength={64} value={name} onValue={(v) => (setName(v), setProblem(""))} />
      </Field>
      <Field label="Color">
        <ColorPicker value={color} onChange={setColor} />
      </Field>
      <KeyValue
        rows={[
          ["Branch", template ? "n/a (template dir is copied as-is)" : (i && branchOf(i, rt)) || "default"],
          ["Deploy", i ? targetLabel({ backend: i.backend, kubeCluster: i.kubeCluster ?? "" }, clusters) + (missing ? " (missing)" : "") : backendName("BACKEND_TYPE_DEVCONTAINER")],
        ]}
      />
    </Dialog>
  );
}

export function TagDialog({ r, onClose }: { r: Ref; onClose: () => void }) {
  const [tag, setTag] = useState(currentInstance(r)?.tag ?? "");
  const [problem, setProblem] = useState("");
  const submit = async (v = tag.trim()) => {
    try {
      await rpc("SetInstanceMetadata", { fleet: r.fleet, instance: r.instance, tag: v });
      notify("success", v ? `Tagged ${refKey(r)}: ${v}` : `Cleared tag for ${refKey(r)}`);
      onClose();
    } catch (e) {
      setProblem(errorText(e));
    }
  };
  return (
    <Dialog
      title="Tag instance"
      subtitle={refKey(r)}
      size="sm"
      onClose={onClose}
      onSubmit={() => void submit()}
      footer={
        <>
          {currentInstance(r)?.tag && <Button variant="ghost" onClick={() => void submit("")}>Clear tag</Button>}
          <div className="spacer" />
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" onClick={() => void submit()}>Save</Button>
        </>
      }
    >
      <Field label="Tag" error={problem}>
        <Input data-autofocus maxLength={128} placeholder="short description" value={tag} onValue={setTag} />
      </Field>
    </Dialog>
  );
}

export function CloneDialog({ source, onClose }: { source: Ref; onClose: () => void }) {
  const [name, setName] = useState("");
  const [problem, setProblem] = useState("");
  const submit = async () => {
    const n = name.trim();
    if (!n) return setProblem("Name cannot be empty");
    const p = await problemWith("instanceName", n);
    if (p) return setProblem(p);
    if (!data().state?.fleets[source.fleet]) return setProblem(`Fleet ${source.fleet} not found`);
    if (!currentInstance(source)) return setProblem(`Source instance ${refKey(source)} not found`);
    if (currentInstance({ fleet: source.fleet, instance: n })) return setProblem(`Instance ${source.fleet}/${n} already exists`);
    onClose();
    await runClone(source, n);
  };
  return (
    <Dialog
      title="Clone instance"
      subtitle={`From ${refKey(source)}`}
      size="sm"
      onClose={onClose}
      onSubmit={() => void submit()}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" onClick={() => void submit()}>Clone</Button>
        </>
      }
    >
      <Field label="Name of the clone" hint="It gets the source's workspace, branch, tag and color, and runs where the source runs." error={problem}>
        <Input data-autofocus placeholder="destination-name" maxLength={64} value={name} onValue={(v) => (setName(v), setProblem(""))} />
      </Field>
    </Dialog>
  );
}
