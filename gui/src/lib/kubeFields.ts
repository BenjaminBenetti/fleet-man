// The settings of a cluster connection: their paths, how each is shown and
// edited, and what unset means (internal/tui/kube_editor_fields.go).
import type { KubeCapabilities, KubeCluster, KubeClusterStatus, KubeToleration } from "../api/proto.gen";

export type FieldKind = "text" | "choice" | "class" | "bool" | "tri" | "int" | "optint" | "list" | "paths" | "map" | "tolerations" | "yaml";

export interface KubeField {
  /** The proto path, as a FieldMask names it. */
  path: string;
  label: string;
  kind: FieldKind;
  options?: string[];
  classes?: "storage" | "snapshot" | "runtime";
  /** What unset means. */
  def?: string;
  note?: string;
  shown?: (c: KubeCapabilities | undefined) => boolean;
}

export interface KubeGroup {
  key: string;
  title: string;
  fields: KubeField[];
}

export const TOP_FIELDS: KubeField[] = [
  { path: "displayName", label: "Name", kind: "text", def: "the connection id" },
  { path: "kubeconfigPaths", label: "Kubeconfig", kind: "paths", note: "files on fleetd's host" },
  { path: "namespace", label: "Namespace", kind: "text" },
];

export const GROUPS: KubeGroup[] = [
  {
    key: "storage",
    title: "Storage",
    fields: [
      { path: "sharedStorageClass", label: "Shared storage", kind: "class", classes: "storage", def: "auto", note: "the fleets' shares" },
      { path: "shareSize", label: "Share size", kind: "text", def: "10Gi" },
      { path: "shareRetention", label: "Share on destroy", kind: "choice", options: ["", "retain"], def: "delete" },
      { path: "storageClass", label: "Instance disks", kind: "class", classes: "storage", def: "auto" },
      { path: "diskSize", label: "Disk size", kind: "text", def: "50Gi", note: "each, automation too" },
      { path: "autoExpandDisk", label: "Auto-expand disks", kind: "tri", def: "on", note: "+50% at 90% full" },
      { path: "snapshotClass", label: "Snapshot class", kind: "class", classes: "snapshot", def: "auto" },
      { path: "cloneMethod", label: "Clone method", kind: "choice", options: ["", "snapshot", "csi-clone", "copy"], def: "auto" },
      { path: "cloneConsistency", label: "Clone consistency", kind: "choice", options: ["", "stop-source"], def: "auto", note: "stop-source scales the source to 0 for the final copy" },
      { path: "backupWorkspaceOnStop", label: "Back up on stop", kind: "bool", note: "export the workspace to fleetd's host" },
      { path: "nodeLocalAck", label: "Node-local OK", kind: "bool", note: "accept losing a disk with its node" },
    ],
  },
  {
    key: "caches",
    title: "Caches",
    fields: [
      { path: "cacheStorageClass", label: "Cache storage", kind: "class", classes: "storage", def: "auto" },
      { path: "cacheSizes.debcache", label: "apt cache", kind: "text", def: "10Gi" },
      { path: "cacheSizes.imagecache", label: "Image cache", kind: "text", def: "20Gi" },
      { path: "cacheSizes.buildkit", label: "Buildkit cache", kind: "text", def: "20Gi" },
      { path: "allowSharedBuildkit", label: "Shared Buildkit", kind: "tri", def: "allowed", note: "a permission: each fleet's Buildkit toggle decides" },
      { path: "deleteCacheVolumesOnDestroy", label: "Delete on destroy", kind: "bool", note: "else kept for a warm restart" },
      { path: "dindAddressPool", label: "DinD address pool", kind: "text", def: "docker's", note: "a CIDR (/24 networks) or base=<cidr>,size=<bits>" },
      { path: "blockMetadata", label: "Block metadata", kind: "tri", def: "on", note: "pods cannot reach 169.254.0.0/16" },
      { path: "serviceImages.buildkitRootless", label: "Buildkit image", kind: "text", def: "pinned default" },
      { path: "serviceImages.buildkit", label: "Rootful Buildkit", kind: "text", def: "pinned default" },
      { path: "serviceImages.debcache", label: "apt cache image", kind: "text", def: "pinned default" },
      { path: "serviceImages.imagecache", label: "Image cache image", kind: "text", def: "pinned default" },
      { path: "serviceImages.dind", label: "DinD image", kind: "text", def: "pinned default", note: "a docker:<version>-dind image, for docker.sock binds" },
    ],
  },
  {
    key: "resources",
    title: "Resources & quotas",
    fields: [
      { path: "resources.cpuRequest", label: "CPU request", kind: "text", def: "500m" },
      { path: "resources.memoryRequest", label: "Memory request", kind: "text", def: "2Gi" },
      { path: "resources.cpuLimit", label: "CPU limit", kind: "text", def: "none", note: "throttles even on an idle node; for a limits.cpu quota" },
      { path: "memoryLimit", label: "Memory limit", kind: "text", def: "8Gi", note: "each instance, at least its request; 0 = off" },
      { path: "resources.autopilotMemory", label: "Autopilot memory", kind: "text", def: "4Gi", note: "the memory request; limits equal requests", shown: (c) => !!c?.autopilot },
      { path: "maxInstances", label: "Max instances", kind: "int", def: "no limit" },
      { path: "maxTotalDisk", label: "Max total disk", kind: "text", def: "no limit" },
      { path: "automationFireInterval", label: "Trigger interval", kind: "text", def: "30s", note: "per trigger; 0 = off" },
      { path: "automationMaxPerAgent", label: "Runs per agent", kind: "optint", def: "4", note: "0 = off; extra runs queue" },
    ],
  },
  {
    key: "image",
    title: "Image",
    fields: [
      { path: "image.mode", label: "Delivery", kind: "choice", options: ["", "node-load", "registry", "gateway"], def: "auto" },
      { path: "image.registry", label: "Registry", kind: "text", def: "none" },
      { path: "image.insecureRegistry", label: "Insecure registry", kind: "bool" },
      { path: "image.pullSecrets", label: "Pull secrets", kind: "list", def: "none" },
      { path: "image.managedPullSecret", label: "Managed secret", kind: "tri", def: "on", note: "from the registry login on fleetd's host" },
      { path: "image.builder", label: "Builder", kind: "text", def: "default" },
      { path: "image.platform", label: "Platform", kind: "text", def: "the nodes'" },
      { path: "image.retention", label: "Retention", kind: "text", def: "72h" },
      { path: "image.uploadPacePercent", label: "Upload pace %", kind: "optint", def: "80", note: "0 = unpaced" },
    ],
  },
  {
    key: "security",
    title: "Security",
    fields: [
      { path: "allowPrivileged", label: "Allow privileged", kind: "tri", def: "auto" },
      { path: "debugCapabilities", label: "Debug caps", kind: "choice", options: ["", "require"], def: "auto", note: "auto: drop SYS_PTRACE/seccomp with a warning when denied" },
      { path: "hostGateway", label: "Host gateway", kind: "choice", options: ["", "off"], def: "auto" },
      { path: "runtimeClass", label: "Runtime class", kind: "class", classes: "runtime", def: "the cluster's" },
      { path: "serviceAccount", label: "Service account", kind: "text", def: "namespace default" },
      { path: "protectFromDrain", label: "Protect from drain", kind: "bool", note: "a PodDisruptionBudget per instance" },
    ],
  },
  {
    key: "advanced",
    title: "Advanced",
    fields: [
      { path: "podOverridesYaml", label: "Pod overrides", kind: "yaml", def: "none" },
      { path: "extraPath", label: "Extra PATH", kind: "paths", def: "none", note: "for login plugins" },
      { path: "pluginEnv", label: "Plugin env", kind: "list", note: "NAME passes fleetd's value, NAME=value sets it" },
      { path: "nodeSelector", label: "Node selector", kind: "map", def: "none" },
      { path: "tolerations", label: "Tolerations", kind: "tolerations", def: "none" },
      { path: "rebuildExport", label: "Rebuild export", kind: "choice", options: ["", "off"], def: "auto", note: "auto: a rebuild builds from the instance's workspace; off: from the daemon host's copy as it is" },
    ],
  },
];

export const ALL_FIELDS = [...TOP_FIELDS, ...GROUPS.flatMap((g) => g.fields)];

/** The client-settable fields the editor has no row for: the context is
 * picked, not typed. */
export const PICKED = ["context"];

/** What to type, for the kinds that are not plain text. */
export function inputHint(f: KubeField): string {
  switch (f.kind) {
    case "list":
      return "comma-separated";
    case "paths":
      return "absolute paths on fleetd's host, ':'-separated";
    case "map":
      return "key=value, key=value";
    case "tolerations":
      return "key=value:Effect@seconds, key:Effect, * (every taint)";
    case "int":
    case "optint":
      return `a whole number; empty = ${f.def ?? "none"}`;
  }
  return "";
}

export function fieldValue(c: KubeCluster | undefined, path: string): unknown {
  let v: unknown = c;
  for (const p of path.split(".")) v = v && typeof v === "object" ? (v as Record<string, unknown>)[p] : undefined;
  return v;
}

/** The field's value as its input shows it; "" is unset. */
export function fieldText(f: KubeField, c: KubeCluster | undefined): string {
  const v = fieldValue(c, f.path);
  switch (f.kind) {
    case "bool":
      return v ? "on" : "off";
    case "tri":
      return v === undefined || v === null ? "" : v ? "on" : "off";
    case "int":
      return v ? String(v) : "";
    case "optint":
      return v === undefined || v === null ? "" : String(v);
    case "list":
      return ((v as string[] | undefined) ?? []).join(", ");
    case "paths":
      return ((v as string[] | undefined) ?? []).join(":");
    case "map":
      return Object.entries((v as Record<string, string> | undefined) ?? {})
        .map(([k, x]) => `${k}=${x}`)
        .sort()
        .join(", ");
    case "tolerations":
      return ((v as KubeToleration[] | undefined) ?? []).map(formatToleration).join(", ");
  }
  return (v as string | undefined) ?? "";
}

/** Parses what was typed into the value to send; undefined clears the field. */
export function parseField(f: KubeField, text: string): unknown {
  const t = text.trim();
  switch (f.kind) {
    case "yaml":
      return t ? `${t}\n` : undefined;
    case "choice":
      if (t && t !== "auto" && !f.options?.includes(t)) throw new Error(`${f.label}: one of ${f.options?.map((o) => o || f.def).join(", ")}`);
      return t === "auto" || !t ? undefined : t;
    case "bool":
    case "tri":
      if (!t && f.kind === "tri") return undefined;
      if (/^(on|true|yes|1)$/i.test(t)) return true;
      if (/^(off|false|no|0)$/i.test(t)) return false;
      throw new Error(`${f.label}: on or off`);
    case "int":
    case "optint":
      if (!t) return undefined;
      if (!/^[+-]?\d+$/.test(t) || Math.abs(Number(t)) > 2147483647) throw new Error(`${f.label}: a whole number`);
      return Number(t);
    case "list":
    case "paths":
      return t
        .split(f.kind === "list" ? "," : ":")
        .map((x) => x.trim())
        .filter(Boolean);
    case "map": {
      const out: Record<string, string> = {};
      for (const part of t.split(",").map((x) => x.trim()).filter(Boolean)) {
        const at = part.indexOf("=");
        if (at <= 0 || !part.slice(0, at).trim()) throw new Error(`${f.label}: key=value pairs, comma-separated`);
        out[part.slice(0, at).trim()] = part.slice(at + 1).trim();
      }
      return out;
    }
    case "tolerations":
      return t
        .split(",")
        .map((x) => x.trim())
        .filter(Boolean)
        .map((x) => {
          try {
            return parseToleration(x);
          } catch (e) {
            throw new Error(`${f.label}: ${(e as Error).message}`, { cause: e });
          }
        });
  }
  return t || undefined;
}

/** A KubeCluster with only the field set. */
export function fieldSource(path: string, value: unknown): Record<string, unknown> {
  if (value === undefined) return {};
  const parts = path.split(".");
  return parts.reduceRight<unknown>((v, p) => ({ [p]: v }), value) as Record<string, unknown>;
}

export function formatToleration(t: Partial<KubeToleration>): string {
  let s = t.key || "*";
  if (t.operator !== "Exists") s += `=${t.value ?? ""}`;
  if (t.effect) s += `:${t.effect}`;
  if (t.tolerationSeconds !== undefined && t.tolerationSeconds !== null) s += `@${t.tolerationSeconds}`;
  return s;
}

export function parseToleration(text: string): Partial<KubeToleration> {
  const t: Partial<KubeToleration> = {};
  let s = text;
  const at = s.indexOf("@");
  if (at >= 0) {
    const secs = s.slice(at + 1).trim();
    if (!/^[+-]?\d+$/.test(secs)) throw new Error(`"${text}": seconds after @ must be a number`);
    t.tolerationSeconds = String(Number(secs));
    s = s.slice(0, at);
  }
  const colon = s.indexOf(":");
  if (colon >= 0) {
    t.effect = s.slice(colon + 1).trim();
    s = s.slice(0, colon);
  }
  s = s.trim();
  const eq = s.indexOf("=");
  const key = (eq >= 0 ? s.slice(0, eq) : s).trim();
  if (key === "*" && eq < 0) t.operator = "Exists";
  else if (!key) throw new Error(`"${text}": a key (or * for every taint)`);
  else if (eq >= 0) {
    t.key = key;
    t.operator = "Equal";
    t.value = s.slice(eq + 1).trim();
  } else {
    t.key = key;
    t.operator = "Exists";
  }
  return t;
}

/** The classes a class field offers, the one set included. */
export function classOptions(f: KubeField, st: KubeClusterStatus | undefined): string[] {
  const caps = st?.capabilities;
  const list = f.classes === "storage" ? (caps?.storageClasses ?? []).map((s) => s.name) : f.classes === "snapshot" ? (caps?.snapshotClasses ?? []) : (caps?.runtimeClasses ?? []);
  const cur = fieldText(f, st?.cluster);
  return [...new Set([...list, ...(cur ? [cur] : [])])];
}

/** What a field's unset value stands for now. */
export function autoText(f: KubeField, st: KubeClusterStatus | undefined): string {
  const caps = st?.capabilities;
  let to = "";
  if (f.path === "sharedStorageClass") to = caps?.sharedStorageClass ?? "";
  else if (f.path === "storageClass") to = caps?.instanceStorageClass ?? "";
  else if (f.path === "image.mode") to = deliveryName(caps?.imageDelivery?.mode);
  else if (f.path === "allowPrivileged" && caps) to = caps.privilegedAllowed ? "on" : "off";
  return to ? `${f.def ?? "auto"} → ${to}` : (f.def ?? "");
}

export function deliveryName(mode: string | undefined): string {
  return { "node-load": "Node load", registry: "Registry", gateway: "Gateway" }[mode ?? ""] ?? mode ?? "";
}

export interface DeliveryOption {
  mode: string;
  label: string;
  reason?: string;
}

/** How images can reach the cluster; `reason` is why one cannot work now. */
export function deliveryOptions(caps: KubeCapabilities | undefined, o: { all: boolean; current: string; auto?: string }): DeliveryOption[] {
  const del = caps?.imageDelivery;
  const auto = o.auto ?? (o.current === "" ? del?.mode : "");
  const out: DeliveryOption[] = [{ mode: "", label: auto ? `Auto → ${deliveryName(auto)}` : "Auto" }];
  if (o.all || o.current === "node-load") {
    out.push({ mode: "node-load", label: "Node load", reason: o.all && caps?.nodes.length && !caps.localCluster ? "the nodes are not a local cluster fleetd loads images into" : undefined });
  }
  out.push({ mode: "registry", label: "Registry" });
  out.push({ mode: "gateway", label: "Gateway", reason: del && !del.gatewayRegistry ? del.gatewayReason || "not available" : undefined });
  return out;
}

/** A default name for a new connection of a context. */
export function defaultName(context: string, namespace: string, taken: string[]): string {
  const used = new Set(taken.map((t) => t.toLowerCase()));
  for (const name of [context, `${context}/${namespace}`]) {
    let n = name;
    // The daemon's limit is in bytes.
    for (let max = 63; new TextEncoder().encode(n).length > 63; max--) n = midCut(name, max);
    if (n && !used.has(n.toLowerCase())) return n;
  }
  return "";
}

export function midCut(s: string, max: number): string {
  if (s.length <= max) return s;
  const half = (max - 1) / 2;
  return `${s.slice(0, Math.ceil(half))}…${s.slice(s.length - Math.floor(half))}`;
}
