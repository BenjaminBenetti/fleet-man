import { describe, expect, it } from "vitest";
import type * as Wire from "../api/proto.gen";
import { ApplicationFrames, EMPTY, logLines, STARTING, tracesOf } from "./messages";

const frame = (part: Partial<Wire.ApplicationFrame>): Wire.ApplicationFrame => ({
  snapshot: false, more: false, groups: [], nodes: [], edges: [], removedGroups: [], removedNodes: [], removedEdges: [], ...part,
});
const web: Wire.AppNode = {
  id: "web", group: "site", name: "web", kind: "web", status: "running", image: "web:2", product: "", runtime: "nodejs",
  reason: "", cause: "", actions: ["logs", "shell", "stop"], ports: [80, 8080], published: [8080],
  forwardable: [80], corrected: false, actionToken: "first",
  memory: "10485760", since: "1800000123456", restarts: 0, cpu: 0,
  shell: { dockerId: "a".repeat(64), dockerSocket: "", podmanId: "", context: "", namespace: "", pod: "", container: "" },
};
const db: Wire.AppNode = { ...web, id: "db", name: "data", kind: "vector-db", runtime: "", product: "qdrant", shell: undefined };
const site: Wire.AppGroup = { id: "site", name: "shop", kind: "compose", where: "compose.yaml", canForget: false };
const declared = { id: "web>db", from: "web", to: "db", source: "declared" };
const depends = { ...declared, plumbing: false };
const sources: Wire.AppSources = {
  telemetry: "", standIn: "", sampled: false, missed: false, telemetryDetail: "",
  engine: "own", helper: "ready", detail: "", socket: "", user: "", otherContainers: 0, finishedContainers: 0,
  files: [{ path: "compose.yaml", services: ["web", "data"], canStart: true }], clusters: [],
};

describe("WatchApplication", () => {
  it("publishes a complete snapshot only when its last frame arrives", () => {
    const stream = new ApplicationFrames();
    expect(stream.receive(frame({ snapshot: true, more: true, groups: [site], nodes: [web], edges: [depends] }))).toBeUndefined();
    const first = stream.receive(frame({ nodes: [db], sources }))!;
    expect(first.app.groups).toEqual([site]);
    expect(first.app.edges).toEqual([declared]);
    expect(first.app.nodes[0]).toMatchObject({
      memory: 10485760, since: 1800000123456, cpu: 0, restarts: 0, exitCode: undefined,
      ports: [80, 8080], published: [8080], shell: { dockerId: web.shell!.dockerId },
      actions: web.actions, product: undefined, runtime: "nodejs",
    });
    expect(first.app.nodes[1]).toMatchObject({ kind: "database", product: "qdrant" });
    expect(first.sources).toMatchObject({ engine: sources.engine, helper: sources.helper, files: sources.files, clusters: [] });
    expect(first.sources.telemetry).toBeUndefined();

    expect(stream.receive(frame({ more: true, nodes: [{ ...db, status: "stopped", exitCode: 0, cpu: undefined }] }))).toBeUndefined();
    const next = stream.receive(frame({ removedEdges: [depends.id] }))!;
    expect(first.app.edges).toHaveLength(1);
    expect(first.app.nodes[1]!.status).toBe("running");
    expect(next.app.edges).toEqual([]);
    expect(next.app.nodes[0]).toBe(first.app.nodes[0]);
    expect(next.app.nodes[1]).toMatchObject({ status: "stopped", exitCode: 0, cpu: undefined });
    expect(next.sources).toBe(first.sources);
    expect(stream.receive(frame({ removedNodes: ["web", "db"], removedGroups: ["site"] }))!.app).toEqual(EMPTY);
  });

  it("replaces sources as a unit and clears absent entries on a fresh snapshot", () => {
    const stream = new ApplicationFrames();
    stream.receive(frame({ snapshot: true, nodes: [web, db], edges: [depends], sources }));
    const second = stream.receive(frame({ removedNodes: ["db"], sources: { ...sources, files: [], engine: "shared", otherContainers: 4 } }))!;
    expect(second.app.edges).toEqual([]);
    expect(second.sources).toMatchObject({ files: [], engine: "shared", otherContainers: 4 });
    expect(stream.receive(frame({ snapshot: true }))).toEqual({ app: EMPTY, sources: STARTING });
  });

  it("keeps forward-compatible nodes and groups and skips unknown kinds of connections", () => {
    const stream = new ApplicationFrames();
    const node = { ...web, kind: "constructor", product: "new-web", status: "__proto__" };
    const snap = stream.receive(frame({ snapshot: true, groups: [{ ...site, kind: "next" }], nodes: [node, db], edges: [depends] }))!;
    expect(snap.app.nodes[0]).toMatchObject({ kind: "unknown", product: "new-web", status: "unknown" });
    expect(snap.app.groups[0]!.kind).toBe("containers");
    expect(stream.receive(frame({ edges: [{ ...depends, source: "new" }] }))!.app.edges).toEqual([]);
  });

  it("drops measurements when a call becomes a socket or a declaration, including across split frames", () => {
    const stream = new ApplicationFrames();
    const traffic = { ...depends, source: "traces", rps: 0.5, errors: 0, p50: 0, p95: 1.25 };
    const first = stream.receive(frame({ snapshot: true, nodes: [web, db], edges: [traffic] }))!;
    expect(first.app.edges[0]).toMatchObject({ source: "traces", rps: 0.5, errors: 0, p50: 0, p95: 1.25 });
    stream.receive(frame({ edges: [{ ...traffic, source: "sockets", plumbing: true }], more: true }));
    expect(stream.receive(frame({}))!.app.edges).toEqual([{ ...declared, source: "sockets", plumbing: true }]);
    expect(stream.receive(frame({ edges: [{ ...traffic, source: "declared" }] }))!.app.edges).toEqual([declared]);
    expect(first.app.edges[0]!.rps).toBe(0.5);
    const bad = { ...traffic, rps: -1, errors: 4, p50: Infinity, p95: undefined };
    expect(stream.receive(frame({ edges: [bad] }))!.app.edges).toEqual([{ ...declared, source: "traces" }]);
  });

  it("preserves source limitations and distinguishes a missing signal from false", () => {
    const s = { ...sources, telemetry: "receiving", standIn: "collector:4317", sampled: true, missed: true, telemetryDetail: "token=qa-collector" };
    const stream = new ApplicationFrames();
    const first = stream.receive(frame({ nodes: [{ ...web, telemetry: true }, { ...db, telemetry: false }], sources: s }))!;
    expect(first.app.nodes.map((n) => n.telemetry)).toEqual([true, false]);
    expect(first.sources).toMatchObject({ telemetry: "receiving", sampled: true, missed: true, standIn: "collector:4317" });
    expect(first.sources.telemetryDetail).toBe(s.telemetryDetail);
    const old = stream.receive(frame({ nodes: [web], sources }))!;
    expect(old.app.nodes[0]!.telemetry).toBeUndefined();
    expect(old.sources.telemetry).toBeUndefined();
    expect(old.sources.standIn).toBeUndefined();
  });

  it("keeps a verified first listen distinct from later silence and an older daemon", () => {
    const stream = new ApplicationFrames();
    const next = (s: Partial<Wire.AppSources>) => stream.receive(frame({ sources: { ...sources, ...s } }))!.sources;
    expect(next({ telemetry: "none-seen", waiting: true, hasTraces: false, standIn: "otel:4317" }))
      .toMatchObject({ waiting: true, hasTraces: false, standIn: "otel:4317" });
    expect(next({ telemetry: "nothing-listening", waiting: false, hasTraces: true, unservedTarget: "collector:4318" }))
      .toMatchObject({ waiting: false, hasTraces: true, unservedTarget: "collector:4318" });
    const url = "http://user:qa-pass@collector:4318/Logs?token=AbC#part";
    expect(next({ unservedTarget: url }).unservedTarget).toBe(url);
    expect(next({ standIn: url }).standIn).toBe(url);
    expect(next({}).hasTraces).toBeUndefined();
    expect(next({}).waiting).toBeUndefined();
  });

  it("keeps distinct cluster contexts and explicit pod targets", () => {
    const cluster = { name: "local", context: "kind-dev", state: "on", detail: "", canStart: false, starting: false, actionToken: "local-v1" };
    const remote = { ...cluster, name: "remote", context: "work-other", state: "remote", actionToken: undefined };
    const shell = { context: "kind-dev", namespace: "default", pod: "web-56d9", container: "nginx" };
    const snap = new ApplicationFrames().receive(frame({
      snapshot: true, sources: { ...sources, clusters: [cluster, { ...remote, actionToken: "", canStart: true }] },
      nodes: [{ ...web, corrected: true, replicas: { ready: 0, want: 0 }, shell: { ...web.shell!, ...shell, dockerId: "" } }],
    }))!;
    expect(snap.sources.clusters).toEqual([cluster, remote]);
    expect(snap.app.nodes[0]).toMatchObject({ shell, replicas: { ready: 0, want: 0 }, corrected: true, actionToken: "first", forwardable: [80] });
  });

  it("keeps Start for a stopped local profile after minikube removes its context", () => {
    const cluster = { name: "mini", context: "", state: "off", detail: "Cluster stopped", canStart: true, starting: false, actionToken: "profile" };
    const snap = new ApplicationFrames().receive(frame({
      snapshot: true, sources: { ...sources, clusters: [cluster, { ...cluster, name: "" }, { ...cluster, name: "token=123secret" }, { ...cluster, name: "mini\x1b[31m" }] },
    }))!;
    expect(snap.sources.clusters![0]).toEqual(cluster);
    expect(snap.sources.clusters!.map((c) => c.canStart)).toEqual([true, false, true, false]);
  });

  it("preserves display fields and only offers Start with the original path", () => {
    const name = "token=123secret", path = name + "/compose.yaml";
    const reason = "Health check failing: password=qa-check";
    const snap = new ApplicationFrames().receive(frame({
      groups: [{ ...site, name, where: path }], nodes: [{ ...web, image: name, reason }],
      sources: { ...sources, helper: "failed", detail: name, files: [
        { path, services: [name], canStart: true },
        { path: "\x1b[0m" + path, services: [], canStart: true },
      ] },
    }))!;
    expect(snap.app.groups[0]).toMatchObject({ name, where: path });
    expect(snap.app.nodes[0]).toMatchObject({ image: name, reason });
    expect(snap.sources.detail).toBe(name);
    expect(snap.sources.files![0]).toEqual({ path, services: [name], canStart: true, canOpen: true });
    expect(snap.sources.files![1]).toMatchObject({ path, canStart: false, canOpen: false });
  });
});

it("decodes links to traces and keeps span data intact for display and copy", () => {
  const id = "a".repeat(32), time = "1800000123456";
  const reply: Wire.QueryApplicationTelemetryReply = {
    traces: [{
      id, time, name: "GET /?password=private", error: true, duration: 5.125, moreSpans: true,
      spans: [{ id: "01", parent: "", name: "sql", node: "web", kind: "client", peer: "db", start: 0.125,
        duration: 4.75, error: "token=private", attributes: { "db.password": "private", "db.system": "postgresql", "db.statement": "select 'password=private'" } },
      { id: "02", parent: "", name: "request", node: "web", kind: "server", caller: "gateway",
        peer: "", start: 0, duration: 5.125, error: "", attributes: {} }],
    }],
    lines: [{ time, node: "web", level: "error", text: "query failed", cut: 0, previous: false, traceId: id }],
    nextCursor: "",
  };
  const [trace] = tracesOf(reply);
  expect(logLines(reply)[0]!.traceId).toBe(trace!.id);
  expect(trace).toMatchObject({ id, time: Number(time), error: true, duration: 5.125, moreSpans: true });
  expect(trace!.spans[0]).toMatchObject({ parent: undefined, peer: "db", start: 0.125, duration: 4.75, attributes: { "db.system": "postgresql" } });
  expect(trace!.spans[1]?.caller).toBe("gateway");
  expect(trace!.name).toBe(reply.traces[0]!.name);
  expect(trace!.spans[0]!.error).toBe("token=private");
  expect(trace!.spans[0]!.attributes).toEqual(reply.traces[0]!.spans[0]!.attributes);
});

it("converts log timestamps and keeps cuts and text for display or copy", () => {
  const line = { time: "1800000123456", node: "web", text: "password=123secret", level: "warn", cut: 30, previous: true, traceId: "" };
  const lines = logLines({ lines: [line, { ...line, level: "new", text: "ok", cut: 0, previous: false }], dropped: 0 });
  expect(lines[0]).toMatchObject({ node: "web", time: 1800000123456, level: "warn", cut: 30, previous: true });
  expect(lines[0]!.text).toBe(line.text);
  expect(lines[1]).toMatchObject({ text: "ok", level: "info", cut: undefined, previous: undefined });
});

it("keeps a Podman shell distinct from a Docker or instance shell", () => {
  const podmanId = "c".repeat(64);
  const shell = { ...web.shell!, dockerId: "", podmanId };
  const view = new ApplicationFrames().receive(frame({ snapshot: true, nodes: [{ ...web, shell }] }))!;
  expect(view.app.nodes[0]?.shell).toEqual({ podmanId });
});

it("keeps the socket selection when opening an auto-detected engine's shell", () => {
  const shell = { ...web.shell!, dockerSocket: "runtime" };
  const view = new ApplicationFrames().receive(frame({ snapshot: true, nodes: [{ ...web, shell }] }))!;
  expect(view.app.nodes[0]?.shell).toEqual({ dockerId: shell.dockerId, dockerSocket: "runtime" });
});
