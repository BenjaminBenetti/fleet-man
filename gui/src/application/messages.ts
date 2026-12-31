// The only translation from FleetService's application messages to the panel.
// Keep one decoder per WatchApplication stream. Nothing from a partial update
// may replace the picture or escape into the next connection.
import { workspacePath } from "../lib/files";
import type * as Wire from "../api/proto.gen";
import type { App, AppEdge, AppGroup, AppNode, Cluster, Kind, LogLine, ShellTarget, Sources, Span, Status, Trace } from "./model";
import { cleanApp, cleanLogs, cleanText, cleanTraces } from "./shared/clean";
import { KIND, STATE } from "./shared/words";

export interface Snapshot {
  app: App;
  sources: Sources;
}

export const EMPTY: App = { groups: [], nodes: [], edges: [] };
export const STARTING: Sources = { engine: "none", helper: "starting" };

// Some catalogue entries have a more specific role than the shapes on the map.
const SHAPES: Record<string, Kind> = {
  "vector-db": "database", "object-storage": "storage", "admin-ui": "admin",
  "cloud-emulator": "service", "model-server": "service", workflow: "worker",
  secrets: "identity", gateway: "proxy", coordination: "service", exporter: "observability",
};

function kindOf(k: string): Kind {
  if (Object.hasOwn(KIND, k)) return k as Kind;
  return Object.hasOwn(SHAPES, k) ? SHAPES[k]! : "unknown";
}

function groupOf({ id, name, kind, where, canForget }: Wire.AppGroup): AppGroup {
  return {
    id, name, where: where || undefined, canForget,
    kind: kind === "compose" || kind === "instance" || kind === "kubernetes" ? kind : "containers",
  };
}

function shellOf(s: Wire.AppShell | undefined): ShellTarget | undefined {
  if (!s) return;
  if (s.dockerId) return { dockerId: s.dockerId, dockerSocket: s.dockerSocket || undefined };
  if (s.podmanId) return { podmanId: s.podmanId };
  const { context, namespace, pod, container } = s;
  if (context && namespace && pod && container) return { context, namespace, pod, container };
}

function nodeOf(n: Wire.AppNode): AppNode {
  return {
    id: n.id, name: n.name, group: n.group || undefined,
    kind: kindOf(n.kind), product: n.product || undefined, runtime: n.runtime || undefined,
    status: Object.hasOwn(STATE, n.status) ? n.status as Status : "unknown",
    reason: n.reason || undefined, cause: n.cause || undefined, exitCode: n.exitCode,
    image: n.image || undefined, ports: n.ports, published: n.published, forwardable: n.forwardable,
    replicas: n.replicas, restarts: n.restarts, cpu: n.cpu, telemetry: n.telemetry,
    memory: n.memory === undefined ? undefined : Number(n.memory),
    since: n.since === undefined ? undefined : Number(n.since),
    actions: n.actions, actionToken: n.actionToken || undefined, corrected: n.corrected, shell: shellOf(n.shell),
  };
}

const measured = (n?: number): number | undefined => n !== undefined && Number.isFinite(n) && n >= 0 ? n : undefined;

/** An edge keeps its id while discovery replaces a declaration with a
 * socket or a measured call, and when the measurement expires. */
function edgeOf({ id, from, to, source, plumbing, rps, errors, p50, p95 }: Wire.AppEdge): AppEdge | undefined {
  if (source !== "traces" && source !== "sockets" && source !== "declared") return;
  const edge: AppEdge = { id, from, to, source };
  if (plumbing) edge.plumbing = true;
  if (source === "traces") {
    edge.rps = measured(rps);
    edge.errors = errors !== undefined && errors <= 1 ? measured(errors) : undefined;
    edge.p50 = measured(p50);
    edge.p95 = measured(p95);
  }
  return edge;
}

function telemetryOf(state: string): Sources["telemetry"] {
  switch (state) {
    case "receiving": case "nothing-listening": case "encrypted": case "none-seen": case "off": return state;
  }
}

function sourcesOf(s: Wire.AppSources): Sources {
  const clusters: Cluster[] = [];
  for (const c of s.clusters) {
    if (c.state !== "on" && c.state !== "off" && c.state !== "remote") continue;
    const name = cleanText(c.name || c.context);
    clusters.push({
      name, state: c.state, context: c.context, detail: cleanText(c.detail),
      // minikube stop can remove the context. The verified local profile
      // remains addressable by name even after a fresh watch.
      canStart: c.state === "off" && !!c.canStart && !c.starting && !!name && name === c.name,
      starting: c.starting, actionToken: c.actionToken || undefined,
    });
  }
  return {
    engine: s.engine === "own" || s.engine === "shared" || s.engine === "denied" ? s.engine : "none",
    helper: s.helper === "ready" || s.helper === "starting" ? s.helper : "failed",
    detail: cleanText(s.detail), user: cleanText(s.user), socket: cleanText(s.socket),
    telemetry: telemetryOf(s.telemetry), standIn: s.standIn ? cleanText(s.standIn) : undefined,
    unservedTarget: s.unservedTarget ? cleanText(s.unservedTarget) : undefined,
    waiting: s.waiting, hasTraces: s.hasTraces,
    sampled: s.sampled, missed: s.missed, telemetryDetail: s.telemetryDetail ? cleanText(s.telemetryDetail) : undefined,
    otherContainers: s.otherContainers, finishedContainers: s.finishedContainers, clusters,
    files: s.files.map((f) => {
      const path = cleanText(f.path);
      const canOpen = f.path === path && workspacePath(path);
      return { path, services: f.services.map(cleanText), canOpen, canStart: f.canStart && canOpen };
    }),
  };
}

export class ApplicationFrames {
  private groups = new Map<string, AppGroup>();
  private nodes = new Map<string, AppNode>();
  private edges = new Map<string, AppEdge>();
  private sources = STARTING;

  receive(frame: Wire.ApplicationFrame): Snapshot | undefined {
    if (frame.snapshot) {
      this.groups.clear();
      this.nodes.clear();
      this.edges.clear();
      this.sources = STARTING;
    }
    for (const id of frame.removedGroups) this.groups.delete(id);
    for (const id of frame.removedNodes) this.nodes.delete(id);
    for (const id of frame.removedEdges) this.edges.delete(id);
    for (const group of frame.groups) this.groups.set(group.id, groupOf(group));
    for (const node of frame.nodes) this.nodes.set(node.id, nodeOf(node));
    for (const raw of frame.edges) {
      const edge = edgeOf(raw);
      if (edge) this.edges.set(edge.id, edge);
      else this.edges.delete(raw.id);
    }
    if (frame.sources) this.sources = sourcesOf(frame.sources);
    if (frame.more) return;

    const app = cleanApp({
      groups: [...this.groups.values()],
      nodes: [...this.nodes.values()],
      edges: [...this.edges.values()].filter((e) => this.nodes.has(e.from) && this.nodes.has(e.to)),
    });
    return { app, sources: this.sources };
  }
}

export function logLines(reply: Wire.ApplicationLogsReply | Wire.QueryApplicationTelemetryReply): readonly LogLine[] {
  return cleanLogs(reply.lines.map(({ time, node, level, text, cut, previous, traceId }) => ({
    time: Number(time), node, text, cut: cut || undefined, previous: previous || undefined,
    traceId: traceId || undefined,
    level: level === "debug" || level === "warn" || level === "error" ? level : "info",
  })));
}

function spanOf(s: Wire.AppSpan): Span {
  const { id, node, name, kind, start, duration, attributes } = s;
  return {
    id, node, name, start, duration, attributes,
    parent: s.parent || undefined, peer: s.peer || undefined, error: s.error || undefined,
    caller: (kind === "server" || kind === "consumer") && s.caller && s.caller !== node ? s.caller : undefined,
    kind: kind === "server" || kind === "client" || kind === "producer" || kind === "consumer" ? kind : "internal",
  };
}

export function tracesOf(reply: Wire.QueryApplicationTelemetryReply): readonly Trace[] {
  return cleanTraces(reply.traces.map(({ id, name, time, duration, error, spans, moreSpans }) => ({
    id, name, time: Number(time), duration, error, spans: spans.map(spanOf), moreSpans,
  })));
}
