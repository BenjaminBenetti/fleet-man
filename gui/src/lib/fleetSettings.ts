import type { Accelerator, CoderParameter, Fleet, GetCoderTemplateParamsReply, KubeClusterStatus } from "../api/proto.gen";

/** Where a mount's data is on the daemon host without a folder of its own. */
export const mountPreview = (fleet: string, path: string) => `~/.fleet/workspaces/${fleet}/.mnt/${path.replace(/^\/+/, "")}`;

/** " (synced with a, b)": the clusters the fleet has instances on. */
export function syncedWith(f: Fleet, clusters: KubeClusterStatus[] | undefined): string {
  const ids = new Set(f.instances.map((i) => i.kubeCluster).filter(Boolean));
  const names = [...ids].map((id) => clusters?.find((c) => c.cluster?.id === id)?.cluster?.displayName || String(id)).sort();
  return names.length ? ` (synced with ${names.join(", ")})` : "";
}

/** Takes over a template's parameters, keeping the values that were set. */
export function mergeCoder(have: CoderParameter[], preset: string, reply: GetCoderTemplateParamsReply): { parameters: CoderParameter[]; paramsChanged: boolean; presetDropped: boolean } {
  const old = new Map(have.map((p) => [p.name, p]));
  const parameters = reply.parameters.map((p) => {
    const out: CoderParameter = { name: p.name, value: old.get(p.name)?.value ?? "" };
    if (p.defaultValue) out.defaultValue = p.defaultValue;
    if (p.displayName) out.displayName = p.displayName;
    if (p.description) out.description = p.description;
    if (p.type) out.type = p.type;
    return out;
  });
  return { parameters, paramsChanged: JSON.stringify(parameters) !== JSON.stringify(have.map(clean)), presetDropped: !!preset && !reply.presets.includes(preset) };
}

function clean(p: CoderParameter): CoderParameter {
  const out: CoderParameter = { name: p.name, value: p.value ?? "" };
  if (p.defaultValue) out.defaultValue = p.defaultValue;
  if (p.displayName) out.displayName = p.displayName;
  if (p.description) out.description = p.description;
  if (p.type) out.type = p.type;
  return out;
}

/** The smallest non-zero per-instance memory limit, in GB (fleet.MinInstanceMemoryLimitGB). */
export const MIN_INSTANCE_MEMORY_GB = 0.5;

/** The largest per-instance memory limit, in GB (fleet.MaxInstanceMemoryLimitGB). */
export const MAX_INSTANCE_MEMORY_GB = 65536;

/** Reads a per-instance memory limit in GB as the server checks it: blank or 0 is no limit, else a number from the minimum to the maximum. A string is the reason it is refused. */
export function parseInstanceMemoryLimit(text: string): number | string {
  const t = text.trim().replace(/\s*gb$/i, "");
  if (!t) return 0;
  const gb = Number(t);
  if (gb === 0) return 0;
  if (!Number.isFinite(gb) || gb < MIN_INSTANCE_MEMORY_GB || gb > MAX_INSTANCE_MEMORY_GB) return `Enter 0 (no limit) or a number of GB from ${MIN_INSTANCE_MEMORY_GB} to ${MAX_INSTANCE_MEMORY_GB}`;
  return gb;
}

/** A per-instance memory limit as its input shows it: "" for none. */
export const instanceMemoryLimitText = (gb: number | undefined): string => (gb && gb > 0 ? String(gb) : "");

/** Auto is useful for a cluster even when the daemon host has no GPU. Keep
 * a saved choice visible if hardware changes, without offering it for new use. */
export function acceleratorOptions(selected: string, devices: Accelerator[] | undefined) {
  const options = [{ value: "auto", label: "Auto" }, ...(devices ?? []).map((d) => ({ value: d.id, label: d.name }))];
  if (!selected || options.some((o) => o.value === selected)) return options;
  return [...options, { value: selected, label: devices ? `${selected} · Unavailable` : selected, disabled: true }];
}
