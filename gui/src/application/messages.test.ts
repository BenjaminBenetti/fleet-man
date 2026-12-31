import { describe, expect, it } from "vitest";
import type * as Wire from "../api/proto.gen";
import { ApplicationFrames, EMPTY, logLines, STARTING } from "./messages";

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

  it("keeps forward-compatible nodes and groups and draws only declared dependencies", () => {
    const stream = new ApplicationFrames();
    const node = { ...web, kind: "constructor", product: "new-web", status: "__proto__" };
    const snap = stream.receive(frame({ snapshot: true, groups: [{ ...site, kind: "next" }], nodes: [node, db], edges: [depends] }))!;
    expect(snap.app.nodes[0]).toMatchObject({ kind: "unknown", product: "new-web", status: "unknown" });
    expect(snap.app.groups[0]!.kind).toBe("containers");
    for (const source of ["traces", "sockets", "new"]) {
      expect(stream.receive(frame({ edges: [{ ...depends, source }] }))!.app.edges).toEqual([]);
    }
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
      snapshot: true, sources: { ...sources, clusters: [cluster, { ...cluster, name: "" }, { ...cluster, name: "token=123secret" }] },
    }))!;
    expect(snap.sources.clusters![0]).toEqual(cluster);
    expect(snap.sources.clusters!.map((c) => c.canStart)).toEqual([true, false, false]);
  });

  it("masks diagnostic and display fields and never offers a rewritten file path for Start", () => {
    const dirty = "token=123secret";
    const snap = new ApplicationFrames().receive(frame({
      groups: [{ ...site, name: dirty, where: dirty }], nodes: [{ ...web, image: dirty, reason: dirty }],
      sources: { ...sources, helper: "failed", detail: dirty, files: [{ path: dirty, services: [dirty], canStart: true }] },
    }))!;
    expect(JSON.stringify(snap)).not.toContain("123secret");
    expect(snap.sources.files![0]).toMatchObject({ canStart: false, canOpen: false });
  });
});

it("converts log timestamps, keeps cuts and masks secrets before display or copy", () => {
  const line = { time: "1800000123456", node: "web", text: "password=123secret", level: "warn", cut: 30, previous: true, traceId: "" };
  const lines = logLines({ lines: [line, { ...line, level: "new", text: "ok", cut: 0, previous: false }], dropped: 0 });
  expect(lines[0]).toMatchObject({ node: "web", time: 1800000123456, level: "warn", cut: 30, previous: true });
  expect(lines[0]!.text).not.toContain("123secret");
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
