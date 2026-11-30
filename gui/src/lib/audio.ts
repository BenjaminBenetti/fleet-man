// Which microphone and which speakers (internal/tui/mic.go, output.go).
import type { InstanceRuntime, KubeClusterStatus, MicSources, OutputTargets, State } from "../api/proto.gen";

export const SEP = "\u0001";

interface Device {
  id: string;
  label: string;
}

export interface MicPick {
  client: string;
  device: string;
}

interface MicContext {
  self: string;
  /** This machine's devices, once listed. */
  devices?: Device[];
  sources?: MicSources;
}

function micDevices(client: string, c: MicContext): Device[] | undefined {
  if (client === c.self && c.devices) return c.devices;
  const s = c.sources?.sources.find((x) => x.client === client);
  return s?.devicesListed ? s.devices : undefined;
}

export function micChoices(c: MicContext): MicPick[] {
  const out: MicPick[] = [{ client: "", device: "" }];
  if (!c.sources) {
    // A daemon that never pushed its clients predates selecting one.
    for (const d of c.devices ?? []) out.push({ client: "", device: d.id });
    return out;
  }
  const add = (client: string) => {
    out.push({ client, device: "" });
    for (const d of micDevices(client, c) ?? []) out.push({ client, device: d.id });
  };
  if (c.devices || c.sources.sources.some((s) => s.client === c.self)) add(c.self);
  for (const s of c.sources.sources) if (s.client !== c.self) add(s.client);
  return out;
}

export function micLabel(p: MicPick, c: MicContext): string {
  const here = p.client === "" || p.client === c.self;
  const list = micDevices(p.client || c.self, c);
  const device = !p.device ? "System default" : (list?.find((d) => d.id === p.device)?.label ?? (list ? `System default (${p.device} not found ${here ? "here" : "there"})` : p.device));
  if (!p.client) return p.device ? `Automatic · ${device}` : "Automatic";
  const attached = c.sources?.sources.some((s) => s.client === p.client);
  const who = p.client === c.self ? `${p.client} (this machine)` : attached === false ? `${p.client} (not connected)` : p.client;
  return `${who} · ${device}`;
}

export function micStatusText(st: { state: string; instances: string[] | null; detail?: string; fellBack?: boolean; standInFor?: string } | undefined, sources: MicSources | undefined, self: string): string {
  switch (st?.state) {
    case "live": {
      const notes = [st.fellBack && "configured device not found here — recording the system default", st.standInFor && `${st.standInFor} is not connected — recording this machine's system default in its place`].filter(Boolean);
      return `● live → ${(st.instances ?? []).join(", ")}${notes.length ? ` (${notes.join("; ")})` : ""}`;
    }
    case "idle": {
      const now = sources?.sources.find((s) => s.source);
      if (now && now.client !== self) return `standby — ${now.client} is the microphone source${now.recording ? "  ● live there" : ""}`;
      return "idle — microphone closed until an instance records";
    }
    case "error":
      return `error  ${st.detail ?? ""}`;
    case "unsupported":
      return "unsupported  this daemon predates the microphone; update it";
    case "disabled":
      return "disabled on the daemon";
  }

  return "connecting…";
}

export function outputChoices(t: OutputTargets | undefined): MicPick[] {
  const out: MicPick[] = [{ client: "", device: "" }];
  for (const x of t?.targets ?? []) {
    out.push({ client: x.client, device: "" });
    for (const d of x.devices) out.push({ client: x.client, device: d.id });
  }
  return out;
}

export function outputLabel(p: MicPick, t: OutputTargets | undefined): string {
  if (!p.client) return "Auto";
  const target = t?.targets.find((x) => x.client === p.client);
  if (!target) return `${p.client} — disconnected`;
  if (!p.device) return `${p.client} — System default`;
  const d = target.devices.find((x) => x.id === p.device);
  if (d) return `${p.client} — ${d.label}`;
  return target.devicesListed ? `${p.client} — device unavailable (System default)` : `${p.client} — ${p.device}`;
}

/** Where sound goes now. */
export function outputRoute(p: MicPick, t: OutputTargets | undefined): string {
  const now = t?.targets.find((x) => x.selected);
  if (!now) return "Waiting for a client with audio output";
  return `Output on ${now.client}${p.client && now.client !== p.client ? ` while ${p.client} is disconnected` : ""}`;
}

/** The instances that cannot have audio, and why. */
export function audioNote(state: State | undefined, runtime: Record<string, InstanceRuntime>, clusters: KubeClusterStatus[] | undefined): string {
  const counts = new Map<string, number>();
  for (const [name, f] of Object.entries(state?.fleets ?? {})) {
    for (const i of f.instances) {
      const reason = runtime[`${name}/${i.name}`]?.kube?.audioUnavailable;
      if (!reason) continue;
      const cluster = clusters?.find((c) => c.cluster?.id === i.kubeCluster)?.cluster?.displayName || i.kubeCluster;
      const k = `(cluster ${cluster}: ${reason})`;
      counts.set(k, (counts.get(k) ?? 0) + 1);
    }
  }
  return [...counts].map(([k, n]) => `no audio on ${n} ${n === 1 ? "instance" : "instances"} ${k}`).sort().join("; ");
}
