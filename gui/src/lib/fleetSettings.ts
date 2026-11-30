import type { CoderParameter, Fleet, GetCoderTemplateParamsReply, KubeClusterStatus } from "../api/proto.gen";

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
