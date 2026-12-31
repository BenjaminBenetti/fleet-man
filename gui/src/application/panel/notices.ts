// Why something one expects on the map is not there, and what to do about it.
import type { App, Sources } from "../model";

export type NoticeAction = "retry-helper" | "collect" | "stop-collecting";
export interface Notice {
  /** Another id is another notice: hiding one does not hide the next. */
  id: string;
  about: "helper" | "engine" | "cluster" | "telemetry";
  tone: "info" | "warning" | "neutral";
  title: string;
  text: string;
  action?: { id: NoticeAction; label: string; tip?: string };
  /** It goes on by itself. */
  waiting?: boolean;
  /** It cannot be hidden: without it the map would be taken for what is so now. */
  stays?: boolean;
}

/** The most important first. */
export function notices(app: App, s: Sources, { waiting, to }: { /** Fleet collects, and nothing has come yet. */ waiting?: boolean; /** Where the apps send it: "otel-collector:4317". */ to?: string } = {}): Notice[] {
  const out: Notice[] = [];
  if (s.helper === "failed") out.push({ id: "helper", about: "helper", tone: "warning", title: "Fleet's helper has stopped", text: s.detail || "This is how it was then, nothing new comes in.", action: { id: "retry-helper", label: "Try again" }, stays: true });
  if (s.helper === "starting") out.push({ id: "helper-starting", about: "helper", tone: "info", title: "Fleet's helper is starting", text: "This is brought up to date once it is ready.", waiting: true, stays: true });
  if (s.engine === "denied") out.push({ id: "denied", about: "engine", tone: "warning", title: "No permission to use Docker", text: "Fleet cannot open the Docker socket. Its containers are missing here." });
  for (const c of s.clusters ?? []) {
    if (c.state === "off") out.push({ id: `cluster-${c.context}`, about: "cluster", tone: "neutral", title: `The cluster ${c.name} is off`, text: c.detail || "What runs in it is missing here." });
  }
  if (s.engine === "shared" && s.otherContainers) out.push({
    id: "shared", about: "engine", tone: "neutral", title: "Shared Docker engine",
    text: `${s.otherContainers} ${s.otherContainers === 1 ? "container belongs" : "containers belong"} elsewhere and ${s.otherContainers === 1 ? "is" : "are"} hidden.`,
  });
  if (s.finishedContainers) out.push({
    id: "finished", about: "engine", tone: "neutral", title: "Finished containers",
    text: `${s.finishedContainers} finished one-off ${s.finishedContainers === 1 ? "container is" : "containers are"} hidden.`,
  });
  // Only a source that actually reports telemetry can produce these notices.
  const telemetry = s.telemetry && app.nodes.length > 1 && s.helper === "ready" ? aboutTelemetry(app, s, waiting, to) : undefined;
  if (telemetry) out.push(telemetry);
  return out;
}

const OFF: Notice["action"] = { id: "stop-collecting", label: "Turn off", tip: "Fleet stops collecting from this instance until you turn it on again" };

function aboutTelemetry(app: App, { telemetry, standIn }: Sources, waiting?: boolean, to?: string): Notice | undefined {
  const seen = new Set(app.edges.filter((e) => !e.plumbing).map((e) => e.source));
  const lines = seen.has("sockets") ? "Lines show open connections only, without rates, times and traces." : seen.has("declared") ? "Dotted lines are only declared in compose files. No connection has been seen yet." : "No connection has been seen yet. A line appears when one container calls another.";
  if (telemetry === "off") return { id: "off", about: "telemetry", tone: "neutral", title: "Telemetry is off", text: `You turned it off for this instance. ${lines}`, action: { id: "collect", label: "Turn on" } };
  if (standIn) {
    // Fleet is part of the user's network now: that is said, and can be undone, also when all is well.
    const why = `Your apps send it to ${standIn}, where nothing else listens.`;
    return waiting ? { id: "stand-in-waiting", about: "telemetry", tone: "info", waiting: true, title: "Fleet is listening for telemetry", text: `${why} Nothing has come yet.`, action: OFF }
      : { id: "stand-in", about: "telemetry", tone: "info", title: "Fleet is collecting telemetry", text: `${why} Fleet makes way when your own collector starts.`, action: OFF };
  }
  if (waiting) return { id: "waiting", about: "telemetry", tone: "info", waiting: true, title: "Listening for telemetry", text: "Nothing has come yet. Apps that were just started can take a minute, and one without requests has nothing to send." };
  if (seen.has("traces")) return undefined;
  const id = `telemetry-${telemetry}-${[...seen].sort().join("-")}`;
  switch (telemetry) {
    case "receiving": return { id, about: "telemetry", tone: "neutral", title: "No traces yet", text: lines };
    case "none-seen": return { id, about: "telemetry", tone: "neutral", title: "No telemetry seen", text: lines };
    case "encrypted": return { id, about: "telemetry", tone: "neutral", title: "Telemetry is encrypted", text: `Fleet cannot read it on its way. ${lines}` };
    case "nothing-listening": return { id, about: "telemetry", tone: "warning", title: "No traces have arrived", text: `Apps here send telemetry to ${to ? `${to}, where` : "an address where"} nothing listens, and fleet cannot listen there for them. ${lines}` };
  }
}
