// Settings → Kubernetes: the cluster connections, their editor and dialogs.
import { ArrowLeft, Check, ChevronRight, CircleDashed, CirclePlay, Copy, KeyRound, LoaderCircle, Plug, Plus, RefreshCw, Ship, Trash2, TriangleAlert, Unplug, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { errorText, rpc } from "../api/client";
import { copyText } from "../api/host";
import type { KubeCapabilities, KubeCheck, KubeCluster, KubeClusterStatus, KubeClusterUser, KubeContext, KubeNamespaceResult, KubeRemoveMode, KubeShareUsage, ListKubeContextsReply } from "../api/proto.gen";
import type { DeepPartial } from "../api/client";
import { openLocal } from "../dock/open";
import { ago, bytes, STATUS } from "../lib/instance";
import { autoText, classOptions, defaultName, deliveryName, deliveryOptions, fieldText, GROUPS, inputHint, parseField, TOP_FIELDS, type KubeField } from "../lib/kubeFields";
import { data, isRemote, onSwitch, useData, useFleets } from "../store/data";
import { useFocus } from "../store/focus";
import {
  cancelTest, checkLabel, clusterKey, clusterLabel, Conflict, draftUsable, findCluster, kubeError, loginCluster, namespaceMissing, namespaceToCreate, runTest, saveField, stateText, stateWord,
  testCluster, update, upsertCluster, usable, useCluster, useKube, usesPlugin, type TestRun,
} from "../store/kube";
import { notify, openDialog } from "../store/ui";
import { Badge, Button, Callout, Card, CommitInput, cx, Empty, Field, IconButton, Input, Segmented, Select, Spinner, Toggle } from "../ui/basic";
import { confirm, Dialog, Loading, prompt } from "../ui/overlay";
import { Section, SettingRow, SwitchRow } from "./fleet";
import { LocalCommand } from "./simple";

const toneOf = (st: KubeClusterStatus | undefined) =>
  st?.state === "KUBE_CLUSTER_STATE_READY" ? "success" : st?.state === "KUBE_CLUSTER_STATE_LIMITED" ? "warning" : st?.state === "KUBE_CLUSTER_STATE_CHECKING" || !st ? "neutral" : "danger";

function StateBadge({ st }: { st: KubeClusterStatus | undefined }) {
  return (
    <Badge tone={toneOf(st)} title={stateText(st)}>
      {st?.state === "KUBE_CLUSTER_STATE_CHECKING" ? <Spinner size={11} /> : null} {st?.state === "KUBE_CLUSTER_STATE_LIMITED" ? "limited" : stateWord(st?.state)}
    </Badge>
  );
}

/** The daemon's host, when it is another machine. */
const on = (host: string | undefined) => (isRemote() && host ? ` @ ${host}` : "");

// ---- the list --------------------------------------------------------------------

export function KubeSection({ cluster, setCluster }: { cluster: string; setCluster: (id: string) => void }) {
  const clusters = useData((s) => s.clusters);
  const focus = useFocus((s) => s.cluster);
  useEffect(() => {
    if (focus) setCluster(focus.id);
  }, [focus]);
  useEffect(() => onSwitch(() => setCluster("")), []);
  if (cluster) return <ClusterEditor key={cluster} id={cluster} back={() => setCluster("")} />;
  return (
    <>
      <Section
        id="kubernetes"
        title="Kubernetes"
        hint="Cluster connections instances can deploy to. Contexts come from the kubeconfig where fleetd runs."
        actions={<Button variant="soft" size="sm" icon={<Plus size={14} />} onClick={() => connectCluster()}>Connect a cluster</Button>}
      >
        {clusters?.map((st) => <ClusterCard key={st.cluster?.id} st={st} onOpen={() => setCluster(st.cluster?.id ?? "")} />)}
        {clusters?.length === 0 && (
          <Empty icon={<Ship size={20} />} title="No clusters connected" actions={<Button variant="primary" onClick={() => connectCluster()}>Connect a cluster</Button>}>
            Instances run as pods on the clusters you connect.
          </Empty>
        )}
        {!clusters && <Loading what="Asking the daemon…" />}
      </Section>
      <p className="faint">⚠ pods/exec, pod create or statefulset patch in a namespace = inside your instances · pod create or PVC / volume snapshot access there = your agent logins</p>
    </>
  );
}

export function usersOf(id: string, fleets: ReturnType<typeof useFleets>) {
  return {
    instances: fleets.flatMap((f) => f.instances.filter((i) => i.kubeCluster === id)).length,
    agents: fleets.flatMap((f) => (f.settings?.agents ?? []).filter((a) => a.kubeCluster === id)).length,
  };
}

const plural = (n: number, one: string) => (n === 1 ? `1 ${one}` : `${n} ${one}s`);

function ClusterCard({ st, onOpen }: { st: KubeClusterStatus; onOpen: () => void }) {
  const id = st.cluster?.id ?? "";
  const fleets = useFleets();
  const run = useKube((s) => s.tests[clusterKey(id)]);
  const login = useKube((s) => s.logins[id]);
  const used = usersOf(id, fleets);
  return (
    <div className="card cluster" onClick={onOpen}>
      <div className="row">
        <span className="cluster-mark">☸</span>
        <div className="grow">
          <div className="row">
            <b className="truncate">{st.cluster?.displayName || id}</b>
            <StateBadge st={st} />
          </div>
          <p className="muted truncate">
            {st.cluster?.context} · {st.cluster?.namespace}
            {st.capabilities?.version && ` · ${st.capabilities.version}`} · {plural(used.instances, "instance")} · {plural(used.agents, "agent")}
          </p>
        </div>
        <Button size="sm" busy={run?.running} onClick={(e) => (e.stopPropagation(), void testCluster(id))}>Test</Button>
        <IconButton size="sm" variant="danger" tip="Disconnect…" icon={<Trash2 size={14} />} onClick={(e) => (e.stopPropagation(), removeCluster(id))} />
        <ChevronRight size={16} className="faint" />
      </div>
      {!usable(st.state) && st.message && <p className="tone-text-danger">{st.message}</p>}
      {st.state === "KUBE_CLUSTER_STATE_LIMITED" && st.message && <p className="tone-text-warning">{st.message}</p>}
      <RunLines run={run} />
      {login?.running && <p className="muted">login on fleetd: {deviceLine(login.device)}</p>}
      {login?.error && <p className="tone-text-danger">✕ login: {login.error}</p>}
      {st.warnings.map((w) => <p key={w} className="tone-text-warning">⚠ {w}</p>)}
    </div>
  );
}

function RunLines({ run }: { run: TestRun | undefined }) {
  if (run?.running) return <div className="row wrap muted"><Spinner size={12} /> testing… {run.checks.slice(-4).map((c) => <CheckMark key={c.name} c={c} />)}</div>;
  if (run?.error && run.error !== "cancelled") return <p className="tone-text-danger">✕ test: {run.error}</p>;
  return null;
}

function deviceLine(d: { url: string; code: string } | undefined): string {
  if (!d) return "waiting for the login plugin…";
  if (d.url && d.code) return `open ${d.url} and enter the code ${d.code}`;
  return d.url ? `open ${d.url}` : `enter the code ${d.code}`;
}

function CheckMark({ c }: { c: KubeCheck }) {
  return (
    <span className="check-mark" data-tip={c.detail}>
      <CheckIcon c={c} /> {checkLabel(c.name)}
    </span>
  );
}

function CheckIcon({ c }: { c: KubeCheck }) {
  switch (c.result) {
    case "KUBE_CHECK_RESULT_PASS":
      return <Check size={13} className="tone-text-success" />;
    case "KUBE_CHECK_RESULT_WARN":
      return <TriangleAlert size={13} className="tone-text-warning" />;
    case "KUBE_CHECK_RESULT_FAIL":
      return <X size={13} className="tone-text-danger" />;
    case "KUBE_CHECK_RESULT_RUNNING":
      return <LoaderCircle size={13} className="spin" />;
  }
  return <CircleDashed size={13} className="faint" />;
}

function CheckRow({ c }: { c: KubeCheck }) {
  return (
    <div className="check">
      <CheckIcon c={c} />
      <b>{checkLabel(c.name)}</b>
      <div className="grow">
        <span className="muted wrap-text selectable">{c.detail}</span>
        {c.fix && <p className="faint selectable">fix: {c.fix}</p>}
      </div>
    </div>
  );
}

// ---- the editor ------------------------------------------------------------------

const STORAGE_CHECKS = new Set(["root_storage", "shared_storage", "attach_limits", "snapshots", "share_pods"]);
const GROUP_CHECKS: Record<string, string[]> = {
  storage: [...STORAGE_CHECKS],
  caches: ["buildkit"],
  resources: ["limits", "quota"],
  image: ["image_delivery", "image_pull", "delivery"],
  security: ["admission_unprivileged", "admission_debug_caps", "admission_privileged", "network_policy", "metadata"],
};

function ClusterEditor({ id, back }: { id: string; back: () => void }) {
  const st = useCluster(id);
  const run = useKube((s) => s.tests[clusterKey(id)]);
  const login = useKube((s) => s.logins[id]);
  const focus = useFocus((s) => s.cluster);
  const fleets = useFleets();
  const [filter, setFilter] = useState("");
  const body = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (focus?.id !== id) return;
    if (!focus.field) return useFocus.setState({ cluster: undefined });
    const path = camel(focus.field);
    const el = body.current?.querySelector<HTMLElement>(`[data-field="${path}"]`);
    el?.scrollIntoView({ block: "center" });
    el?.classList.add("is-flash");
    el?.querySelector<HTMLElement>("input, select, button, textarea")?.focus();
    useFocus.setState({ cluster: undefined });
  }, [focus, !st]);
  const seen = useRef(false);
  if (st) seen.current = true;
  useEffect(() => {
    if (!st && seen.current) back();
  }, [!st]);
  if (!st) return <Empty title="That connection is gone" actions={<Button onClick={back}>Back</Button>} />;
  const used = usersOf(id, fleets);
  const caps = st.capabilities;
  const q = filter.trim().toLowerCase();
  const matches = (f: KubeField) => (!f.shown || f.shown(caps)) && (!q || `${f.label} ${f.path} ${f.note ?? ""}`.toLowerCase().includes(q));
  const expires = caps?.credentialsExpireAt ? Date.parse(caps.credentialsExpireAt) - Date.now() : undefined;
  return (
    <div className="stack" ref={body}>
      <div className="row">
        <Button size="sm" variant="ghost" icon={<ArrowLeft size={14} />} onClick={back}>Clusters</Button>
        <span className="spacer" />
        <Input className="filter" placeholder="Filter settings" value={filter} onValue={setFilter} />
      </div>
      <Card className="cluster-head">
        <div className="row">
          <span className="cluster-mark is-big">☸</span>
          <div className="grow">
            <div className="row"><h1 className="truncate">{st.cluster?.displayName || id}</h1><StateBadge st={st} /></div>
            <p className="muted">
              {[caps?.version, caps && `${[...new Set(caps.nodeArchs)].join(", ")} × ${plural(caps.nodes.length, "node")}`, st.checkedAt && `checked ${ago(st.checkedAt)}`, st.deepCheckedAt && `deep test ${ago(st.deepCheckedAt)}`, `${plural(used.instances, "instance")}, ${plural(used.agents, "agent")}`].filter(Boolean).join(" · ")}
            </p>
          </div>
        </div>
        <div className="row wrap">
          <Button size="sm" icon={<CirclePlay size={14} />} busy={run?.running} onClick={() => void testCluster(id)}>Test</Button>
          <Button size="sm" disabled={run?.running} tip={`Throwaway pods in ${st.cluster?.namespace ?? ""} (minutes)`} onClick={() => void testCluster(id, { deep: true })}>Deep test</Button>
          {usesPlugin(st) && <Button size="sm" icon={<KeyRound size={14} />} busy={login?.running} onClick={() => void loginCluster(id)}>Login on fleetd</Button>}
          {usesPlugin(st) && !isRemote() && st.cluster && <Button size="sm" onClick={() => loginHere(st.cluster!)}>Login here</Button>}
          <span className="spacer" />
          <Button size="sm" variant="danger" icon={<Unplug size={14} />} onClick={() => removeCluster(id)}>Disconnect…</Button>
        </div>
        {login?.running && <Callout tone="info">{deviceLine(login.device)}</Callout>}
        {login?.error && <Callout tone="danger">login: {login.error}</Callout>}
        {!usable(st.state) && st.message && <Callout tone="danger">{st.message}</Callout>}
        {st.state === "KUBE_CLUSTER_STATE_LIMITED" && st.message && <Callout tone="warning">{st.message}</Callout>}
        <RunLines run={run} />
        {expires !== undefined && expires < 24 * 3600_000 && <Callout tone="warning">credentials expire {expires > 0 ? `in ${span(expires)}` : "now"}</Callout>}
      </Card>
      <Section id="connection" title="Connection">
        <SettingRow label="Context" hint={used.instances + used.agents > 0 ? "Re-point: same cluster only" : undefined}>
          <Button size="sm" icon={<Plug size={13} />} onClick={() => connectCluster(id)}>{st.cluster?.context || "choose…"}</Button>
        </SettingRow>
        {TOP_FIELDS.filter(matches).map((f) => (
          <FieldRow key={f.path} id={id} st={st} f={f}>
            {f.path === "namespace" && namespaceMissing(st) && (
              <div className="row"><Badge tone="danger">does not exist</Badge><Button size="sm" onClick={() => createNamespace(id)}>Create…</Button></div>
            )}
          </FieldRow>
        ))}
      </Section>
      {!q && <Capabilities st={st} />}
      {GROUPS.map((g) => {
        const fields = g.fields.filter(matches);
        if (!fields.length) return null;
        return (
          <Section key={g.key} id={`kube-${g.key}`} title={g.title} hint={groupHint(g.key, st)} actions={g.key === "storage" ? <Button size="sm" disabled={run?.running} tip="A volume on two nodes, about a minute per class" onClick={() => void testStorage(st)}>Test storage</Button> : undefined}>
            {g.key === "storage" && caps?.storageClassesUnreadable && <Callout tone="warning">StorageClasses are not readable here. Type a class name; the multi-node test still validates it.</Callout>}
            {fields.map((f) => <FieldRow key={f.path} id={id} st={st} f={f} />)}
            {!q && <GroupTail group={g.key} st={st} id={id} />}
          </Section>
        );
      })}
      <p className="faint">Changes apply to new instances; Rebuild applies them to existing ones.</p>
    </div>
  );
}

const camel = (path: string) => path.replace(/_([a-z])/g, (_, c: string) => c.toUpperCase());

function span(ms: number): string {
  const m = Math.round(ms / 60_000);
  return m < 60 ? `${m}m` : `${Math.floor(m / 60)}h${m % 60 ? ` ${m % 60}m` : ""}`;
}

function groupHint(key: string, st: KubeClusterStatus): string {
  const caps = st.capabilities;
  const c = st.cluster;
  switch (key) {
    case "storage": {
      const share = c?.sharedStorageClass || caps?.sharedStorageClass;
      const disk = c?.storageClass || caps?.instanceStorageClass;
      return [share && `share ${share}`, disk && `disks ${disk}`, st.shareMigrations.length && `${st.shareMigrations.length} moving`].filter(Boolean).join(" · ");
    }
    case "caches":
      return `shared buildkit ${c?.allowSharedBuildkit === false ? "off" : "allowed"}`;
    case "security":
      return caps ? `privileged ${caps.privilegedAllowed ? "allowed" : "denied"}${caps.psaLevel ? ` · pod-security level: ${caps.psaLevel}` : ""}` : "";
  }
  return "";
}

function Capabilities({ st }: { st: KubeClusterStatus }) {
  const caps = st.capabilities;
  const hasGPU = caps?.nodes.some((n) => n.gpuResources?.length);
  const checks = st.checks.filter((c) => !STORAGE_CHECKS.has(c.name));
  const passed = checks.filter((c) => c.result === "KUBE_CHECK_RESULT_PASS");
  const rest = checks.filter((c) => c.result !== "KUBE_CHECK_RESULT_PASS");
  const o = caps?.orphans;
  const orphans = o ? [[o.instances, "instance"], [o.shares, "share"], [o.cacheVolumes, "cache volume"], [o.snapshotContents, "snapshot"]].filter(([n]) => n).map(([n, w]) => plural(n as number, w as string)) : [];
  return (
    <Section id="capabilities" title={<>Capabilities <span className="faint">{plural(st.checks.length, "check")}</span></>}>
      {st.checks.length === 0 && <p className="muted">Not checked yet: Test runs the preflight</p>}
      {passed.length > 0 && <div className="row wrap">{passed.map((c) => <CheckMark key={c.name} c={c} />)}</div>}
      {rest.map((c) => <CheckRow key={c.name} c={c} />)}
      {st.warnings.map((w) => <Callout key={w} tone="warning">{w}</Callout>)}
      {caps?.quota.map((x) => <p key={x.resource} className="muted">quota {x.resource}: {x.used} of {x.hard} used</p>)}
      {orphans.length > 0 && <p className="muted">orphaned objects: {orphans.join(", ")} (fleet cluster gc lists them)</p>}
      {caps && caps.nodes.length > 0 && (
        <details className="nodes">
          <summary>{plural(caps.nodes.length, "node")}</summary>
          <table className="table">
            <thead><tr><th>Node</th><th>Arch</th><th>CPU</th><th>Memory</th>{hasGPU && <th>GPU resources</th>}<th>Volumes</th><th /></tr></thead>
            <tbody>
              {caps.nodes.map((n) => (
                <tr key={n.name}>
                  <td className="mono">{n.name}</td><td>{n.arch}</td><td>{n.allocatableCpu}</td><td>{n.allocatableMemory}</td>
                  {hasGPU && <td>{n.gpuResources?.join(", ") || "—"}</td>}
                  <td>{n.attachLimit ? `${n.attached} / ${n.attachLimit}` : n.attached || ""}</td><td className="muted">{n.cordoned ? "cordoned" : n.excluded}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </details>
      )}
    </Section>
  );
}

function FieldRow({ id, st, f, children }: { id: string; st: KubeClusterStatus; f: KubeField; children?: ReactNode }) {
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const value = fieldText(f, st.cluster);
  const auto = autoText(f, st);
  const save = async (text: string) => {
    setProblem("");
    let parsed: unknown;
    try {
      parsed = parseField(f, text);
    } catch (e) {
      return setProblem(errorText(e));
    }
    if (f.kind === "yaml" && text.trim() === value.trim()) return notify("info", `${f.label} unchanged`);
    if (f.path === "sharedStorageClass" && text.trim()) {
      const min = needsConsent(st, text.trim());
      if (min && !(await confirm({ title: "Test this storage class?", body: `${text.trim()}: each volume is at least ${min}, and the multi-node test makes one (billed while it runs).`, confirm: "Save and test it" }))) return notify("info", `${f.label} unchanged`);
    }
    setBusy(true);
    try {
      const ns = await saveField(id, f.path, parsed);
      notify("success", f.path === "allowPrivileged" && parsed === true ? "Privileged allowed" : `Saved ${f.label}`);
      if (ns?.permissionDenied) createNamespace(id, ns);
    } catch (e) {
      if (e instanceof Conflict) notify("warning", `${f.label}: ${e.message}`);
      setProblem(`${f.label}: ${errorText(e)}`);
    }
    setBusy(false);
  };
  let control: ReactNode;
  switch (f.kind) {
    case "bool":
      control = <Toggle label={f.label} checked={value === "on"} disabled={busy} onChange={(v) => void save(v ? "on" : "off")} />;
      break;
    case "tri":
      control = <Segmented value={value} disabled={busy} onChange={(v) => void save(v)} options={[{ value: "", label: auto || "default" }, { value: "on", label: "On" }, { value: "off", label: "Off" }]} />;
      break;
    case "choice":
      control =
        f.path === "image.mode" ? (
          <Segmented
            value={value === "auto" ? "" : value}
            disabled={busy}
            onChange={(v) => void save(v)}
            options={deliveryOptions(st.capabilities, { all: false, current: value === "auto" ? "" : value }).map((o) => ({ value: o.mode, label: o.label, tip: o.reason, disabled: !!o.reason && o.mode !== value }))}
          />
        ) : (
          <Segmented value={value} disabled={busy} onChange={(v) => void save(v)} options={(f.options ?? []).map((o) => ({ value: o, label: o || f.def || "auto" }))} />
        );
      break;
    case "class":
      control = (
        <Select
          value={value}
          disabled={busy}
          options={[{ value: "", label: auto || "auto" }, ...classOptions(f, st).map((o) => ({ value: o, label: o })), { value: "\0", label: "Other…" }]}
          onValue={(v) => {
            if (v !== "\0") return void save(v);
            void prompt({ title: f.label, label: "Class name", hint: "Empty = auto", value, allowEmpty: true, maxLength: 253 }).then((t) => t !== undefined && void save(t));
          }}
        />
      );
      break;
    default:
      control = <CommitInput multiline={f.kind === "yaml"} value={value} disabled={busy} placeholder={auto || f.def || ""} maxLength={4096} onCommit={save} />;
  }
  return (
    <div data-field={f.path} className="field-row">
      <SettingRow label={<>{f.label} {busy && <Spinner size={12} />}</>} hint={[f.note, inputHint(f)].filter(Boolean).join(" · ") || undefined} wide={f.kind === "yaml"}>
        {control}
      </SettingRow>
      {problem && <p className="field-error">{problem}</p>}
      {children}
      <FieldTail st={st} f={f} />
    </div>
  );
}

/** What the last test says under a field. */
function FieldTail({ st, f }: { st: KubeClusterStatus; f: KubeField }) {
  const caps = st.capabilities;
  const check = (name: string) => st.checks.find((c) => c.name === name);
  if (f.path === "sharedStorageClass") {
    const c = check("shared_storage");
    const sc = classNamed(st, st.cluster?.sharedStorageClass || caps?.sharedStorageClass || "");
    return (
      <>
        {caps?.shareRefused ? <Badge tone="danger">fleet shares refused</Badge> : sc && <MultiNode st={st} name={sc.name} />}
        {c?.result === "KUBE_CHECK_RESULT_FAIL" && <CheckRow c={c} />}
        {sc?.shareHint && <p className="tone-text-warning">⚠ {sc.shareHint}</p>}
      </>
    );
  }
  if (f.path === "storageClass") {
    const c = check("root_storage");
    const sc = classNamed(st, st.cluster?.storageClass || caps?.instanceStorageClass || "");
    return (
      <>
        {c && <CheckRow c={c} />}
        {sc?.diskHint && !c?.detail.includes(sc.diskHint) && <p className="tone-text-warning">⚠ {sc.diskHint}</p>}
      </>
    );
  }
  if (f.path === "hostGateway" && isRemote() && st.cluster?.hostGateway !== "off")
    return <p className="tone-text-warning">⚠ fleetd runs on another host: pods that declare host-gateway reach every TCP port listening there, loopback-only ones too</p>;
  if (f.path === "image.mode") return <DeliveryLines st={st} />;
  return null;
}

function DeliveryLines({ st }: { st: KubeClusterStatus }) {
  const del = st.capabilities?.imageDelivery;
  if (!del) return <p className="faint">delivery is shown once the connection has been checked</p>;
  const setting = st.cluster?.image?.mode === "auto" ? "" : (st.cluster?.image?.mode ?? "");
  const pct = del.uploadPacePercent;
  const rate = Number(del.uplinkBytesPerSecond);
  const pull = del.lastPull;
  return (
    <div className="lines">
      {del.mode === "none" ? <p className="tone-text-danger">✕ {del.reason}</p> : setting === "" && del.reason && <p>Auto picked {deliveryName(del.mode)}: {del.reason}</p>}
      {!del.gatewayRegistry && del.gatewayReason && <p>Gateway unavailable: {del.gatewayReason}</p>}
      {del.mode === "registry" && del.registryReachable && !del.registryDeleteSupported && !del.registryDeleteUntested && <p className="tone-text-warning">▲ images past retention stay in the registry: {del.reason}</p>}
      {del.mode === "gateway" && (
        <>
          {del.gatewayFailedStep && <p className="tone-text-danger">✕ the manifest check through the gateway failed at the {del.gatewayFailedStep} step</p>}
          <p>
            {pull ? `last pull ${bytes(Number(pull.bytes))}${pull.startedAt && pull.lastByteAt ? ` in ${Math.max(1, Math.round((Date.parse(pull.lastByteAt) - Date.parse(pull.startedAt)) / 1000))}s` : ""}` : "no pull through the gateway yet"}
            {del.gatewayHost && ` via ${del.gatewayHost}`} · {pct > 0 && pct < 100 ? `paced ${pct}%${rate > 0 ? ` of ${((rate * 8) / 1e6).toFixed(1)} Mbit/s` : ""}` : "unpaced"}
          </p>
          {Number(del.cacheBytes) > 0 && <p>gateway image cache {bytes(Number(del.cacheBytes))} on fleetd (shared by every cluster)</p>}
          <p>a node pulls through the daemon host's upload link; a slow pull delays its other pulls (serializeImagePulls)</p>
        </>
      )}
    </div>
  );
}

function classNamed(st: KubeClusterStatus, name: string) {
  return st.capabilities?.storageClasses.find((c) => (name ? c.name === name : c.isDefault));
}

/** The size a class's volumes have at least, when testing it makes one it was
 * not tested at yet. */
function needsConsent(st: KubeClusterStatus, name: string): string {
  const sc = name ? classNamed(st, name) : undefined;
  if (!sc?.largeMinimum) return "";
  return sc.multiNodeTest && sc.multiNodeTest.result !== "KUBE_CHECK_RESULT_SKIPPED" ? "" : sc.largeMinimum;
}

async function testStorage(st: KubeClusterStatus): Promise<void> {
  const id = st.cluster?.id ?? "";
  if (!st.cluster?.sharedStorageClass) {
    const large = (st.capabilities?.storageClasses ?? []).filter((c) => needsConsent(st, c.name));
    if (large.length) {
      const names = large.map((c) => c.name);
      const also = await confirm({
        title: "Test large classes too?",
        body: `${names.join(", ")}: each volume is at least ${large.at(-1)!.largeMinimum}, and the multi-node test makes one (billed while it runs). The other classes are tested either way.`,
        confirm: "Test it too",
      });
      return testCluster(id, { storage: true, classes: also ? names : [] });
    }
  }
  return testCluster(id, { storage: true });
}

function MultiNode({ st, name }: { st: KubeClusterStatus; name: string }) {
  const sc = classNamed(st, name);
  if (!sc) return null;
  const r = sc.multiNodeTest?.result;
  if (r === "KUBE_CHECK_RESULT_PASS") return <Badge tone="success" title={sc.multiNodeTest?.detail}>✓ multi-node</Badge>;
  if (r === "KUBE_CHECK_RESULT_FAIL" || sc.nodeLocal || sc.block) return <Badge tone="danger" title={sc.multiNodeTest?.detail}>✕ multi-node</Badge>;
  return <Badge>? multi-node</Badge>;
}

function GroupTail({ group, st, id }: { group: string; st: KubeClusterStatus; id: string }) {
  const caps = st.capabilities;
  const checks = st.checks.filter((c) => GROUP_CHECKS[group]?.includes(c.name) && !["root_storage", "shared_storage"].includes(c.name) && (group !== "image" || c.result !== "KUBE_CHECK_RESULT_PASS"));
  return (
    <>
      {checks.map((c) => <CheckRow key={c.name} c={c} />)}
      {group === "caches" && caps && !caps.buildkitAdmitted && caps.buildkitReason && <p className="tone-text-warning">▲ shared Buildkit: {caps.buildkitReason}</p>}
      {group === "storage" && (
        <>
          {caps && caps.storageClasses.length > 0 && (
            <table className="table">
              <thead><tr><th>Class</th><th>Provisioner</th><th>Traits</th><th /></tr></thead>
              <tbody>
                {caps.storageClasses.map((c) => (
                  <tr key={c.name}>
                    <td className="mono">{c.name}</td>
                    <td className="faint">{c.provisioner}</td>
                    <td className="muted">{[c.isDefault && "default", c.block && "block", c.nodeLocal && "node-local", c.bindingMode === "WaitForFirstConsumer" && "WFFC", c.allowExpansion && "expandable", c.reclaimPolicy === "Retain" && "Retain", c.csiClone && "clones"].filter(Boolean).join(", ")}</td>
                    <td><MultiNode st={st} name={c.name} /></td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <Shares id={id} />
          {st.shareMigrations.map((m) => (
            <p key={m.fleet} className={m.state === "failed" || m.state === "blocked" ? "tone-text-warning" : "muted"}>
              ⟳ {m.fleet}'s share moves {m.fromClass || "the default class"} → {m.toClass || "the default class"}: {[m.state, m.detail].filter(Boolean).join(": ")}
            </p>
          ))}
        </>
      )}
    </>
  );
}

function Shares({ id }: { id: string }) {
  const [shares, setShares] = useState<KubeShareUsage[]>([]);
  const [error, setError] = useState("");
  useEffect(() => {
    rpc("GetShareSync", {}, { timeoutMs: 45_000 }).then(
      (r) => setShares(r.fleets.flatMap((f) => f.shares).filter((u) => u.cluster === id).sort((a, b) => a.fleet.localeCompare(b.fleet))),
      (e: unknown) => setError(kubeError(e)),
    );
  }, [id]);
  if (error) return <p className="faint">shares: {error}</p>;
  return (
    <>
      {shares.map((u) => {
        const used = Number(u.usedBytes);
        const cap = Number(u.capacityBytes);
        return (
          <div key={u.fleet + u.claim} className="usage">
            <p className="muted">
              share of {u.fleet}: {u.measured && cap > 0 ? `${bytes(used)} of ${bytes(cap)} (${Math.trunc((used * 100) / cap)}%)` : cap > 0 ? `${bytes(cap)} (not measured: no pod of the fleet runs)` : "not measured"}
              {u.expandable && " · grows when 90% full"}
            </p>
            {u.measured && cap > 0 && <div className="meter"><span style={{ width: `${Math.min(100, (used * 100) / cap)}%` }} /></div>}
            {u.warning && <p className="tone-text-warning">⚠ {u.warning}</p>}
          </div>
        );
      })}
    </>
  );
}

/** Runs a connection's login plugin on this machine, then tests it again. */
function loginHere(c: KubeCluster): void {
  openLocal("kube-login-here", `Login ${c.displayName || c.context}`, JSON.stringify(c), (code) => {
    if (code !== 0) return;
    notify("info", "Login plugin finished; testing again");
    void testCluster(c.id);
  });
}

// ---- connecting ------------------------------------------------------------------

/** Connects a cluster, or points a connection at another context. */
export function connectCluster(repoint = ""): void {
  openDialog((close) => <ConnectDialog repoint={repoint} onClose={close} />);
}

interface Form {
  name?: string;
  namespace?: string;
  mode: string;
  registry: string;
  storage: string;
  nodeLocal: boolean;
}

const EMPTY: Form = { mode: "", registry: "", storage: "", nodeLocal: false };
let drafts = 0;

function ConnectDialog({ repoint, onClose }: { repoint: string; onClose: () => void }) {
  const target = repoint ? findCluster(repoint) : undefined;
  const key = useMemo(() => `draft:${++drafts}`, []);
  const [paths, setPaths] = useState<string[]>(target?.cluster?.kubeconfigPaths ?? []);
  const [list, setList] = useState<ListKubeContextsReply>();
  const [problem, setProblem] = useState("");
  const [filter, setFilter] = useState("");
  const [chosen, setChosen] = useState<KubeContext>();
  const [forms, setForms] = useState<Record<string, Form>>({});
  const [busy, setBusy] = useState("");
  const [again, setAgain] = useState(0);
  const [tested, setTested] = useState("");
  const [auto, setAuto] = useState<Record<string, { mode?: string; storage?: string }>>({});
  const [login, setLogin] = useState<DeepPartial<KubeCluster>>();
  const testing = useRef<Promise<TestRun>>(undefined);
  const run = useKube((s) => s.tests[key]);
  useEffect(() => {
    setList(undefined);
    setProblem("");
    rpc("ListKubeContexts", { kubeconfigPaths: paths }, { timeoutMs: 45_000 }).then(setList, (e: unknown) => setProblem(kubeError(e)));
  }, [paths.join(":"), again]);
  useEffect(() => () => cancelTest(key), []);
  const form = (chosen && forms[chosen.name]) ?? EMPTY;
  const namespace = form.namespace || (chosen?.namespace && chosen.namespace !== "default" ? chosen.namespace : "fleet");
  const name = form.name ?? (chosen ? defaultName(chosen.name, namespace, (data().clusters ?? []).map((c) => c.cluster?.displayName ?? "")) : "");
  // What the last finished test found serves while the next one runs.
  const [found, setFound] = useState<Record<string, KubeCapabilities>>({});
  const caps = run?.result?.capabilities ?? (chosen ? found[chosen.name] : undefined);
  const storageName = form.storage || (chosen ? (auto[chosen.name]?.storage ?? "") : "");
  const sc = caps?.storageClasses.find((c) => c.name === storageName);
  const askNodeLocal = !!sc?.nodeLocal && (caps?.nodes.length ?? 0) > 1;
  const draft = (c: KubeContext, f: Form): DeepPartial<KubeCluster> => ({
    context: c.name,
    kubeconfigPaths: paths,
    namespace: f.namespace || (c.namespace && c.namespace !== "default" ? c.namespace : "fleet"),
    storageClass: f.storage,
    ...(f.mode ? { image: { mode: f.mode, ...(f.mode === "registry" ? { registry: f.registry } : {}) } } : {}),
    ...(f.nodeLocal && askNodeLocal ? { nodeLocalAck: true } : {}),
  });
  const test = (c: KubeContext, f: Form): Promise<TestRun> => {
    testing.current = runDraft(c, f);
    return testing.current;
  };
  const runDraft = async (c: KubeContext, f: Form) => {
    const d = draft(c, f);
    setTested(JSON.stringify(d));
    const r = await runTest(key, { cluster: d });
    const now = r.result?.capabilities;
    if (now) setFound((all) => ({ ...all, [c.name]: now }));
    if (r.error) return r;
    setAuto((a) => ({
      ...a,
      [c.name]: {
        mode: f.mode ? a[c.name]?.mode : (r.result?.capabilities?.imageDelivery?.mode ?? a[c.name]?.mode),
        storage: f.storage ? a[c.name]?.storage : (r.result?.capabilities?.instanceStorageClass ?? a[c.name]?.storage),
      },
    }));
    return r;
  };
  const pick = async (c: KubeContext) => {
    if (busy) return;
    if (!target) {
      setChosen(c);
      void test(c, forms[c.name] ?? EMPTY);
      return;
    }
    setBusy("re-pointing…");
    try {
      const ns = await update(repoint, ["context", "kubeconfigPaths"], { context: c.name, kubeconfigPaths: paths.length ? paths : (list?.kubeconfigPaths ?? []) });
      notify("success", `${clusterLabel(target)} now uses context ${c.name}`);
      onClose();
      if (ns?.permissionDenied) createNamespace(repoint, ns);
    } catch (e) {
      setProblem(`re-point: ${errorText(e)}`);
      setBusy("");
    }
  };
  const change = (p: Partial<Form>, retest = true) => {
    if (!chosen) return;
    const next = { ...form, ...p };
    setForms({ ...forms, [chosen.name]: next });
    if (retest) void test(chosen, next);
  };
  const add = async () => {
    if (!chosen || busy) return;
    let d = draft(chosen, form);
    let r = run;
    if (JSON.stringify(d) !== tested || (!r?.running && !r?.result && !r?.error)) {
      setBusy("testing…");
      r = await test(chosen, form);
      setBusy("");
      if (!draftUsable(r)) return;
    } else if (r?.running) {
      setBusy("testing…");
      r = await testing.current;
      setBusy("");
      if (!draftUsable(r)) return;
    }
    d = { ...d, displayName: name };
    setBusy("connecting…");
    try {
      const reply = await rpc("AddKubeCluster", { cluster: d }, { timeoutMs: 45_000 });
      upsertCluster(reply.cluster);
      const ns = reply.namespace;
      const label = clusterLabel(reply.cluster);
      onClose();
      const id = reply.cluster?.cluster?.id ?? "";
      if (ns?.permissionDenied) {
        notify("warning", `Connected ${label}, but fleet may not create namespace ${ns.namespace}: apply its manifest as someone who may`);
        useFocus.setState({ cluster: { id, field: "namespace", at: Date.now() } });
        createNamespace(id, ns);
      } else {
        notify("success", `Connected ${label}: ${stateWord(reply.cluster?.state)}${ns?.created ? ` · created namespace ${ns.namespace}` : ns?.error ? ` · namespace ${ns.namespace}: ${ns.error}` : ""}`);
        useFocus.setState({ cluster: { id, field: "", at: Date.now() } });
      }
    } catch (e) {
      setProblem(`connect: ${kubeError(e, "connection")}`);
      setBusy("");
    }
  };
  const editPaths = async () => {
    const v = await prompt({
      title: "Kubeconfig files",
      label: "Paths on fleetd's host",
      hint: "Absolute, ':' separates files. Empty: the default kubeconfig.",
      value: paths.join(":"),
      placeholder: "/abs/path/to/kubeconfig",
      maxLength: 1024,
      allowEmpty: true,
    });
    if (v === undefined) return;
    cancelTest(key);
    setChosen(undefined);
    setForms({});
    setAuto({});
    setFilter("");
    setPaths(v.split(":").map((x) => x.trim()).filter(Boolean));
  };
  const q = filter.trim().toLowerCase();
  const shown = (list?.contexts ?? []).filter((c) => !q || `${c.name} ${c.server} ${c.namespace} ${c.cluster}`.toLowerCase().includes(q));
  const fresh = chosen && JSON.stringify(draft(chosen, form)) === tested;
  const ok = fresh && !run?.running && draftUsable(run);
  const failed = fresh && !run?.running && run && !ok;
  return (
    <Dialog
      title={target ? `Re-point ${clusterLabel(target)}` : "Connect a Kubernetes cluster"}
      subtitle={`contexts on fleetd${on(list?.host)} · ${list?.kubeconfigPaths.join(":") ?? "…"}`}
      size="xl"
      onClose={onClose}
      onSubmit={() => void add()}
      footer={
        <>
          <span className="faint">{target ? "The same cluster only, while something uses it" : "Caches, resources, security and the rest: the cluster's settings, once connected"}</span>
          <span className="spacer" />
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          {!target && <Button variant="primary" disabled={!chosen} busy={!!busy} onClick={() => void add()}>{busy || (failed ? "Connect anyway" : ok ? "Connect" : "Test & connect")}</Button>}
        </>
      }
    >
      <div className={cx("connect", !!chosen && "has-form")}>
        <div className="connect-list">
          <div className="row">
            <Input data-autofocus placeholder="Filter" value={filter} onValue={setFilter} />
            <IconButton tip="Read another kubeconfig…" icon={<Plug size={15} />} onClick={() => void editPaths()} />
            <IconButton tip="Read it again" icon={<RefreshCw size={14} />} onClick={() => setAgain(again + 1)} />
          </div>
          {problem && <Callout tone="danger">{problem}</Callout>}
          {!list && !problem && <Loading what="reading the kubeconfig on fleetd…" />}
          {list && shown.length === 0 && <p className="muted">{list.contexts.length ? "no context matches the filter" : "no contexts in this kubeconfig"}</p>}
          <div className="contexts">
            {shown.map((c) => (
              <button key={c.name} type="button" className={cx("context", chosen?.name === c.name && "is-on")} onClick={() => void pick(c)}>
                <div className="row">
                  <b className="truncate">{c.name}</b>
                  {c.current && <Badge>current</Badge>}
                  {c.connected.length > 0 && <Badge tone="success">connected</Badge>}
                </div>
                <small className="truncate">{c.server} · {c.namespace || "default"}</small>
                {c.plugin && <small className={c.pluginMissing ? "tone-text-warning" : ""}>exec: {c.plugin}{c.pluginMissing && ` ⚠ ${c.pluginMissing}`}</small>}
              </button>
            ))}
          </div>
        </div>
        {chosen && !target && (
          <div className="connect-form">
            <Field label="Name" hint={name ? undefined : "(the connection id)"}>
              <Input value={name} maxLength={63} onValue={(v) => change({ name: v }, false)} />
            </Field>
            <Field label="Namespace" hint={namespaceToCreate(run?.checks ?? []) ? "does not exist: fleet creates it, labelled app.kubernetes.io/managed-by=fleet" : !form.namespace && (chosen.namespace || "default") === "default" ? "suggested: the context's is default" : "created when it does not exist"}>
              <CommitInput value={namespace} maxLength={63} onCommit={(v) => change({ namespace: v.trim() })} />
            </Field>
            <Field label="Image delivery" hint={deliveryHint(run, form.mode)}>
              <Segmented
                value={form.mode}
                onChange={(v) => change({ mode: v })}
                options={deliveryOptions(caps, { all: true, current: form.mode, auto: auto[chosen.name]?.mode ?? "" }).map((o) => ({ value: o.mode, label: o.label, disabled: !!o.reason, tip: o.reason }))}
              />
            </Field>
            {form.mode === "registry" && (
              <Field label="Registry" hint="host[:port][/path] the nodes pull from">
                <CommitInput value={form.registry} placeholder="registry.example.com/fleet" maxLength={253} onCommit={(v) => change({ registry: v.trim() })} />
              </Field>
            )}
            <Field label="Storage" hint={run?.running && !caps ? "listing the cluster's classes…" : sc?.diskHint ? `⚠ ${sc.diskHint}` : sc ? [sc.nodeLocal ? "node-local" : sc.block ? "network" : "file share", sc.isDefault && "the cluster's default", sc.allowExpansion && "expandable"].filter(Boolean).join(" · ") : "none listed: type a class name, empty = auto"}>
              {caps?.storageClasses.length ? (
                <Select
                  value={form.storage}
                  options={[{ value: "", label: auto[chosen.name]?.storage ? `auto → ${auto[chosen.name]?.storage}` : "auto" }, ...[...new Set([...caps.storageClasses.map((c) => c.name), ...(form.storage ? [form.storage] : [])])].map((v) => ({ value: v, label: v }))]}
                  onValue={(v) => change({ storage: v })}
                />
              ) : (
                <CommitInput value={form.storage} placeholder="auto" maxLength={253} onCommit={(v) => change({ storage: v.trim() })} />
              )}
            </Field>
            {askNodeLocal && <SwitchRow label="Node-local OK" hint="accept losing an instance's disk with its node (else limited)" checked={form.nodeLocal} onChange={(v) => change({ nodeLocal: v })} />}
            <div className="row wrap">
              <Button size="sm" busy={run?.running} onClick={() => void test(chosen, form)}>Test</Button>
              {chosen.plugin && !isRemote() && <Button size="sm" icon={<KeyRound size={13} />} onClick={() => setLogin(draft(chosen, form))}>Login here</Button>}
              {run?.result && !run.running && <StateBadge st={run.result} />}
            </div>
            {login && (
              <LocalCommand
                kind="kube-login-here"
                arg={JSON.stringify(login)}
                onDone={(code) => {
                  if (code !== 0) return;
                  setLogin(undefined);
                  notify("info", "Login plugin finished; testing again");
                  void test(chosen, form);
                }}
                onClose={() => setLogin(undefined)}
              />
            )}
            {run?.error && run.error !== "cancelled" && <Callout tone="danger">{run.error}</Callout>}
            {run?.result?.message && !run.running && !ok && <Callout tone="danger">{run.result.message}</Callout>}
            {failed && <p className="faint">Settings shows its health; fix and test it there</p>}
            <div className="checks">{run?.checks.map((c) => (c.result === "KUBE_CHECK_RESULT_PASS" ? <CheckMark key={c.name} c={c} /> : <CheckRow key={c.name} c={c} />))}</div>
          </div>
        )}
      </div>
    </Dialog>
  );
}

function deliveryHint(run: TestRun | undefined, mode: string): ReactNode {
  const caps = run?.result?.capabilities;
  const del = caps?.imageDelivery;
  if (!del) return undefined;
  const lines = [
    mode === "" && del.reason && `Auto picked ${deliveryName(del.mode)}: ${del.reason}`,
    ...deliveryOptions(caps, { all: true, current: mode }).filter((o) => o.reason).map((o) => `${o.label} unavailable: ${o.reason}`),
  ].filter(Boolean);
  return lines.map((l, i) => <span key={i} className="block">{l}</span>);
}

// ---- the namespace ---------------------------------------------------------------

export function createNamespace(id: string, refused?: KubeNamespaceResult): void {
  openDialog((close) => <NamespaceDialog id={id} refused={refused} onClose={close} />);
}

function NamespaceDialog({ id, refused, onClose }: { id: string; refused?: KubeNamespaceResult; onClose: () => void }) {
  const st = useCluster(id);
  const ns = refused?.namespace || st?.cluster?.namespace || "";
  const [manifest, setManifest] = useState(refused?.manifest ?? "");
  const [denied, setDenied] = useState(refused?.permissionDenied ? refused.error : "");
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (manifest) return;
    rpc("CreateKubeNamespace", { id, namespace: ns, dryRun: true }, { timeoutMs: 45_000 }).then((r) => setManifest(r.manifest), (e: unknown) => setProblem(kubeError(e)));
  }, []);
  const create = async () => {
    setBusy(true);
    setProblem("");
    try {
      await rpc("CreateKubeNamespace", { id, namespace: ns, dryRun: false }, { timeoutMs: 45_000 });
    } catch (e) {
      const code = (e as { code?: string }).code;
      if (code !== "AlreadyExists") {
        setBusy(false);
        if (code === "PermissionDenied") return setDenied(errorText(e));
        return setProblem(kubeError(e));
      }
    }
    notify("success", `Namespace ${ns} created; testing again`);
    onClose();
    void testCluster(id);
  };
  return (
    <Dialog
      title={`Create namespace ${ns}`}
      subtitle={denied ? "Apply this as someone who may create namespaces, or try again" : "fleet creates exactly this, labels included"}
      onClose={onClose}
      onSubmit={() => manifest && void create()}
      footer={
        <>
          <Button icon={<Copy size={14} />} disabled={!manifest} onClick={() => void copyText(manifest).then(() => notify("success", `Namespace ${ns} manifest copied to clipboard`))}>Copy the manifest</Button>
          <span className="spacer" />
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" busy={busy} disabled={!manifest} onClick={() => void create()}>{denied ? "Try again" : "Create"}</Button>
        </>
      }
    >
      {denied && <Callout tone="warning">{denied}</Callout>}
      {problem && <Callout tone="danger">{problem}</Callout>}
      {manifest ? <pre className="code selectable">{manifest}</pre> : !problem && <Loading what="rendering the manifest…" />}
    </Dialog>
  );
}

// ---- removing --------------------------------------------------------------------

export function removeCluster(id: string): void {
  openDialog((close) => <RemoveDialog id={id} onClose={close} />);
}

function RemoveDialog({ id, onClose }: { id: string; onClose: () => void }) {
  const st = useCluster(id);
  const fleets = useFleets();
  const label = useRef(clusterLabel(st)).current;
  const [busy, setBusy] = useState("");
  const [problem, setProblem] = useState("");
  const [returned, setReturned] = useState<KubeClusterUser[]>();
  const [forget, setForget] = useState(false);
  const [typed, setTyped] = useState("");
  const closed = useRef(false);
  useEffect(() => () => void (closed.current = true), []);
  const users: KubeClusterUser[] = returned ?? [
    ...fleets.flatMap((f) => f.instances.filter((i) => i.kubeCluster === id).map((i) => ({ fleet: f.name, instance: i.name, agent: "", status: i.status }))),
    ...fleets.flatMap((f) => (f.settings?.agents ?? []).filter((a) => a.kubeCluster === id).map((a) => ({ fleet: f.name, instance: "", agent: a.name, status: "INSTANCE_STATUS_UNSPECIFIED" as const }))),
  ];
  const instances = users.filter((u) => u.instance);
  const agents = users.filter((u) => u.agent);
  const missing = !st;
  useEffect(() => {
    if (!missing || busy) return;
    notify("warning", `${label} is not connected any more`);
    onClose();
  }, [missing, busy]);
  const name = st?.cluster?.displayName || id;
  const unreachable = st?.state === "KUBE_CLUSTER_STATE_UNREACHABLE";
  const go = async (mode: KubeRemoveMode, verb: string) => {
    if (mode === "KUBE_REMOVE_MODE_FORGET" && !unreachable) {
      if (!forget) return setForget(true);
      if (typed.trim() !== name) return setProblem("that is not its name");
    }
    const gen = data().conn?.gen;
    setBusy(verb);
    setProblem("");
    try {
      const r = await rpc("RemoveKubeCluster", { id, mode }, { timeoutMs: 600_000 });
      if (data().conn?.gen !== gen) return;
      if (r.removed) {
        notify(r.warnings.length ? "warning" : "success", [`Disconnected ${label}`, ...r.warnings].join(" · "));
        onClose();
      } else if (closed.current) notify("warning", `${label} is still connected: something uses it now`);
      else {
        setReturned(r.users);
        setProblem("it is in use now: choose what happens to what uses it");
      }
    } catch (e) {
      if (data().conn?.gen !== gen) return;
      if (closed.current) notify("error", `Disconnecting ${label} failed: ${kubeError(e)}`);
      else setProblem(kubeError(e));
    }
    setBusy("");
  };
  const close = () => {
    if (busy) notify("info", `${label}: still ${busy.replace("…", "")} on fleetd`);
    onClose();
  };
  return (
    <Dialog title={`Disconnect ${label}`} tone="danger" icon={<Unplug size={18} />} onClose={close} footer={<><Button variant="ghost" onClick={close}>{busy ? "Close" : "Cancel"}</Button>{users.length === 0 && <Button variant="danger" data-autofocus busy={!!busy} onClick={() => void go("KUBE_REMOVE_MODE_REFUSE_IF_USED", "disconnecting…")}>Disconnect</Button>}</>}>
      {problem && <Callout tone="danger">{problem}</Callout>}
      {users.length === 0 ? (
        <p>No instance or agent uses this cluster. Its objects stay in namespace {st?.cluster?.namespace}; fleet's owner Lease is released.</p>
      ) : (
        <>
          <p>{[instances.length && plural(instances.length, "instance"), agents.length && plural(agents.length, "agent")].filter(Boolean).join(" and ")} still use this cluster:</p>
          <div className="list scroll-list">
            {instances.map((u) => <div key={`${u.fleet}/${u.instance}`} className="list-row"><span>{u.fleet}/{u.instance}</span><span className="spacer" /><span className="faint">{STATUS[u.status].word}</span></div>)}
            {agents.map((u) => <div key={`a${u.fleet}/${u.agent}`} className="list-row"><span className="faint">agent</span> {u.fleet}/{u.agent}</div>)}
          </div>
          {busy && <Loading what={busy} />}
          <div className="stack">
            {st?.state === "KUBE_CLUSTER_STATE_CONTEXT_MISSING" && (
              <div className="option">
                <div className="grow"><b>Re-point</b><p className="muted">Was the context renamed? Pick it under its new name.</p></div>
                <Button disabled={!!busy} onClick={() => (onClose(), connectCluster(id))}>Re-point…</Button>
              </div>
            )}
            {instances.length > 0 && (
              <div className="option">
                <div className="grow"><b>Destroy {plural(instances.length, "instance")}, then disconnect</b><p className="muted">{agents.length ? `${plural(agents.length, "agent")} still target it: give them another target first` : "Their disks go with them."}</p></div>
                <Button variant="danger" disabled={!!busy || agents.length > 0} onClick={() => void go("KUBE_REMOVE_MODE_DESTROY_INSTANCES", "destroying the instances…")}>Destroy</Button>
              </div>
            )}
            <div className="option">
              <div className="grow">
                <b>Forget</b>
                <p className="muted">Scale its instances to 0 and leave their volumes.{agents.map((a) => ` Leaves agent ${a.fleet}/${a.agent} without a target.`)}</p>
                {forget && !unreachable && <Field label={`Type ${name} to confirm`}><Input data-autofocus placeholder={name} maxLength={128} value={typed} onValue={setTyped} onKeyDown={(e) => e.key === "Enter" && void go("KUBE_REMOVE_MODE_FORGET", "forgetting…")} /></Field>}
              </div>
              <Button variant="danger" disabled={!!busy || (forget && !unreachable && typed.trim() !== name)} onClick={() => void go("KUBE_REMOVE_MODE_FORGET", "forgetting…")}>Forget</Button>
            </div>
          </div>
        </>
      )}
    </Dialog>
  );
}

