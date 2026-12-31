// Why something one expects on the map is not there, and what to do about it.
import type { App, Cluster, Sources } from "../model";
import { captureLimit } from "../shared/words";

export type NoticeAction = "retry-helper" | "collect" | "stop-collecting";
export interface Notice {
  /** Another id is another notice: hiding one does not hide the next. */
  id: string;
  about: "helper" | "engine" | "cluster" | "telemetry";
  tone: "info" | "warning" | "neutral";
  title: string;
  text: string;
  action?: { id: NoticeAction; label: string; tip?: string } | { id: "start-cluster"; label: string; name: string };
  /** It goes on by itself. */
  waiting?: boolean;
  /** It cannot be hidden: without it the map would be taken for what is so now. */
  stays?: boolean;
}

/** Local feedback while the request is in flight, then the same progress
 * for all viewers. Don't repeat the old connection error as progress. */
export function clusterProgress(c: Cluster, busy?: Readonly<Record<string, string>>): string | undefined {
  if (c.starting && c.detail && c.detail !== `Starting ${c.name}…`) return c.detail;
  if (c.starting || (busy && Object.hasOwn(busy, `cluster-${c.name}`))) return "Waiting for the cluster to answer. This can take a minute.";
}

export function clusterTitle(name: string, detail?: string, canStart?: boolean): string {
  return canStart || detail === "Cluster stopped" ? `The cluster ${name} is off` : `Cluster ${name} is unavailable`;
}

interface NoticeOptions {
  busy?: Readonly<Record<string, string>>;
  remote?: boolean;
  /** Fallback probe for a daemon without the history flag. */
  hasTraces?: boolean;
}

/** The most important first. */
export function notices(app: App, s: Sources, { busy, remote, hasTraces }: NoticeOptions = {}): Notice[] {
  const out: Notice[] = [];
  if (s.helper === "failed") out.push({ id: "helper", about: "helper", tone: "warning", title: "Fleet's helper has stopped", text: s.detail || "This is how it was then, nothing new comes in.", action: { id: "retry-helper", label: "Try again" }, stays: true });
  if (s.helper === "starting") out.push({ id: "helper-starting", about: "helper", tone: "info", title: "Fleet's helper is starting", text: "This is brought up to date once it is ready.", waiting: true, stays: true });
  if (s.engine === "denied") out.push({
    id: "denied", about: "engine", tone: "warning", title: "Container access denied",
    text: s.socket ? `Check the instance user’s permissions on ${s.socket}.` : s.helper === "ready" && s.detail || "Check the container engine’s access policy for this user.",
  });
  if (remote && s.helper === "ready" && !s.telemetry) out.push({
    id: "older-daemon", about: "telemetry", tone: "info", title: "This remote daemon does not support Application telemetry",
    text: "Update the Fleet daemon to see traces and measured calls.",
  });
  if (s.helper === "ready" && s.engine !== "denied" && s.detail) out.push({
    id: `engine-${s.detail}`, about: "engine", tone: "warning",
    title: s.engine === "none" ? "Container access unavailable" : "Container information is incomplete", text: s.detail,
  });
  const limit = captureLimit(s);
  const native = s.engine === "none" && !s.detail && app.nodes.length && app.nodes.every((n) => n.kind === "process");
  if (s.helper === "ready" && native) out.push({
    id: "native", about: "engine", tone: "neutral", title: "Apps running directly in the instance",
    text: "Open a port or an instance shell. Logs, service controls and telemetry need containers.",
  });
  const sharedLimit = limit || "Fleet cannot isolate telemetry on this engine.";
  if (s.engine === "shared" && !s.otherContainers && (!s.telemetry || limit)) out.push({
    id: "shared", about: "engine", tone: "neutral", title: "Shared Docker engine",
    text: s.telemetry ? sharedLimit + " Use a private engine for telemetry." : sharedLimit,
  });
  for (const c of s.clusters ?? []) {
    if (c.state === "on" && c.detail) out.push({
      id: `cluster-info-${c.context || c.name}-${c.detail}`, about: "cluster", tone: "neutral",
      title: `Cluster ${c.name}`, text: c.detail,
    });
    if (c.state !== "off") continue;
    const progress = clusterProgress(c, busy);
    const id = `cluster-${c.context || c.name}`;
    const remembered = app.groups.some((g) => g.kind === "kubernetes" && g.where === c.name);
    out.push(progress ? {
      id, about: "cluster", tone: "info", title: `Starting ${c.name}`,
      text: progress, waiting: true, stays: true,
    } : {
      id, about: "cluster", tone: "neutral", title: clusterTitle(c.name, c.detail, c.canStart),
      text: c.detail && c.detail !== "Cluster stopped" ? c.detail
        : remembered ? "Its workloads are shown as stopped." : "What runs in it is missing here.",
      action: c.canStart && s.helper === "ready" ? { id: "start-cluster", label: `Start ${c.name}`, name: c.name } : undefined,
    });
  }
  if (s.telemetry && s.helper === "ready") {
    let state = limit ? undefined : aboutTelemetry(app, s, s.hasTraces ?? hasTraces);
    if (s.telemetry !== "off") {
      const detail = [
        s.missed && "Fleet missed some calls or logs.",
        s.sampled && (state || s.missed ? "Telemetry is sampled. Numbers include only the calls Fleet saw."
          : "Numbers include only the calls Fleet saw. Times may be based on a sample."),
        limit && !s.missed && !s.sampled && (native || s.engine === "shared") ? undefined : limit || s.telemetryDetail,
      ].filter(Boolean).join(" ");
      if (detail) {
        // Keep diagnostics even when some services are sending useful data.
        const id = [s.missed && "missed", s.sampled && "sampled", s.telemetryDetail].filter(Boolean).join("-");
        if (state) {
          state.text += " " + detail;
          state.id += "-" + id;
          if (s.missed) state.tone = "warning";
        } else state = { id: "telemetry-" + id, about: "telemetry", tone: s.missed ? "warning" : "info",
          title: s.missed ? "Incomplete telemetry" : s.sampled ? "Sampled telemetry" : "Telemetry", text: detail };
      }
    }
    // A stand-in affects the instance's network. Always disclose it, even
    // if several clusters are off and the panel can show only two notices.
    if (state && (s.standIn || s.missed)) out.unshift(state);
    else if (state) out.push(state);
  }
  if (s.engine === "shared" && s.otherContainers) out.push({
    id: "shared", about: "engine", tone: "neutral", title: "Shared Docker engine",
    text: `${s.otherContainers} ${s.otherContainers === 1 ? "container is" : "containers are"} hidden. To match a missing app to this instance, bind a file from the host checkout or use a private engine.${s.telemetry && !limit ? "" : " " + sharedLimit}`,
  });
  if (s.finishedContainers) out.push({
    id: "finished", about: "engine", tone: "neutral", title: "Finished containers",
    text: `${s.finishedContainers} finished one-off ${s.finishedContainers === 1 ? "container is" : "containers are"} hidden.`,
  });
  return out;
}

const OFF: Notice["action"] = { id: "stop-collecting", label: "Turn off", tip: "Fleet stops collecting from this instance until you turn it on again" };

function aboutTelemetry(app: App, { telemetry, standIn, waiting, unservedTarget: to, telemetryDetail }: Sources, hasTraces?: boolean): Notice | undefined {
  const several = app.nodes.length > 1;
  const seen = new Set(app.edges.filter((e) => !e.plumbing).map((e) => e.source));
  const lines = seen.has("sockets") ? "Solid lines show open connections only, without rates, times or traces." : seen.has("declared") ? "Dotted lines show Compose dependencies. No connection has been seen yet." : "No connection has been seen yet. A line appears when one container calls another.";
  if (telemetry === "off") {
    const shown = seen.has("sockets") ? lines : seen.has("declared") ? "Dotted lines show Compose dependencies." : "";
    const text = ["You turned it off for this instance.", shown, telemetryDetail].filter(Boolean).join(" ");
    return { id: "off" + (telemetryDetail ?? ""), about: "telemetry", tone: telemetryDetail ? "warning" : "neutral", title: "Telemetry is off", text, action: { id: "collect", label: "Turn on" } };
  }
  if (standIn) {
    // Fleet is part of the user's network now: that is said, and can be undone, also when all is well.
    const why = `Your apps send it to ${standIn}, where nothing else listens.`;
    return (waiting ?? telemetry === "none-seen") ? { id: "stand-in-waiting", about: "telemetry", tone: "info", waiting: true, title: "Fleet is listening for telemetry", text: `${why} Nothing has come yet.`, action: OFF }
      : { id: "stand-in", about: "telemetry", tone: "info", title: "Fleet is collecting telemetry", text: `${why} Fleet makes way when your own collector starts.`, action: OFF };
  }
  if (!several) return;
  if (waiting) return { id: "waiting", about: "telemetry", tone: "info", waiting: true, title: "Listening for telemetry", text: "Nothing has come yet. Apps that were just started can take a minute, and one without requests has nothing to send." };
  if (seen.has("traces")) return undefined;
  const id = `telemetry-${telemetry}-${[...seen].sort().join("-")}${to ?? ""}`;
  switch (telemetry) {
    case "receiving": return hasTraces ? undefined : { id, about: "telemetry", tone: "neutral", title: "No traces yet", text: lines };
    case "none-seen": return { id, about: "telemetry", tone: "neutral", title: "No telemetry seen", text: lines };
    case "encrypted": return { id, about: "telemetry", tone: "neutral", title: "Telemetry is encrypted", text: `Fleet cannot read it on its way. ${lines}` };
    case "nothing-listening": return { id, about: "telemetry", tone: "warning", title: "No traces have arrived", text: `Apps here send telemetry to ${to ? `${to}, where` : "an address where"} nothing listens, and Fleet cannot listen there for them. ${lines}` };
  }
}
