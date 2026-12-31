import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterAll, describe, expect, it, vi } from "vitest";
import type { Instance, InstanceStatus } from "../../api/proto.gen";
import { ApplicationWatch, type Live } from "../streams";
import type { Sources } from "../model";
import { APP } from "../../../test/application/shop";
import { notices } from "./notices";
import { situationOf } from "./situation";
import { SituationView } from "./SituationView";

vi.hoisted(() => {
  vi.stubGlobal("window", {});
  vi.stubGlobal("document", {});
});
afterAll(() => vi.unstubAllGlobals());

const i = (status: InstanceStatus = "INSTANCE_STATUS_RUNNING"): Instance => ({
  name: "box", status, backend: "BACKEND_TYPE_DEVCONTAINER", warnings: [], automated: false, workflowRun: "",
});
const base = new ApplicationWatch({ fleet: "qa", instance: "box" }).get();
const live = (s: Partial<Sources> = {}, extra: Partial<Live> = {}): Live => ({
  ...base, sources: { helper: "ready", engine: "own", ...s }, ...extra,
});
const empty = (s: Partial<Sources>) => renderToStaticMarkup(createElement(SituationView, { of: situationOf(i(), live(s))! }));

it("distinguishes API policy from socket permissions", () => {
  const denied = { engine: "denied" as const, detail: "The engine refused this request. Check its access policy." };
  expect(empty(denied)).toContain(denied.detail);
  expect(empty(denied)).not.toContain("socket");
  expect(notices(APP, live(denied).sources)[0]?.text).toContain(denied.detail);
  expect(empty({ engine: "denied", socket: "/run/podman/podman.sock" })).toContain("/run/podman/podman.sock");
});

it("does not treat a failed context check as a stopped cluster", () => {
  const failed = { name: "prod", context: "prod", state: "off" as const, detail: "Cannot reach the cluster" };
  const s = { engine: "none" as const, clusters: [failed] };
  expect(empty(s)).not.toMatch(/is off|Start it/);
  expect(notices(APP, live(s).sources)[0]?.title).not.toContain("is off");
  expect(empty({ clusters: [{ ...failed, detail: "Cluster stopped" }] })).toContain("is off");
});

it("claims only what discovery can tell about empty and restricted instances", () => {
  expect(empty({ engine: "none" })).not.toContain("devcontainer.json");
  expect(empty({ engine: "own" })).not.toContain("Docker is ready");
  expect(empty({ engine: "shared", otherContainers: 3 })).not.toContain("Nothing is running");
  expect(empty({ clusters: [{ name: "dev", context: "dev", state: "on", detail: "Access denied" }] })).not.toContain("Nothing is running");
});

describe("Application before there is a map", () => {
  it("puts instance lifecycle before helper state", () => {
    expect(situationOf(undefined, base)).toEqual({ state: "no-instance" });
    expect(situationOf(i("INSTANCE_STATUS_STOPPED"), live({}, { app: APP }))).toMatchObject({ state: "instance-stopped" });
    expect(situationOf(i("INSTANCE_STATUS_STARTING"), base, "working")).toMatchObject({ state: "instance-starting", step: "working" });
    expect(situationOf(i("INSTANCE_STATUS_REBUILDING"), live(), "working")).toMatchObject({ state: "instance-starting", rebuilding: true });
    expect(situationOf(i("INSTANCE_STATUS_FAILED"), base)).toMatchObject({ state: "instance-unavailable", word: "failed" });
  });

  it("explains connection, missing RPC and helper failures separately", () => {
    expect(situationOf(i(), live({}, { lost: 5 }))).toEqual({ state: "disconnected" });
    expect(situationOf(i(), live({}, { unsupported: true }))).toEqual({ state: "unsupported" });
    expect(situationOf(i(), base)).toMatchObject({ state: "helper-starting" });
    expect(situationOf(i(), live({ helper: "failed", detail: "out of space" }))).toEqual({ state: "helper-failed", error: "out of space" });
    expect(situationOf(i(), live({ helper: "failed" }, { app: APP }))).toBeUndefined();
    expect(situationOf(i(), live({}, { app: APP, lost: 5 }))).toBeUndefined();
  });

  it("distinguishes empty, denied and unreachable sources", () => {
    const clusters = [{ name: "mini", context: "test", state: "off" as const }];
    expect(situationOf(i(), live({ engine: "none" }))).toEqual({ state: "no-engine", instance: "box" });
    expect(situationOf(i(), live({ engine: "denied", user: "me" }))).toMatchObject({ state: "denied", user: "me" });
    expect(situationOf(i(), live({ clusters }))).toMatchObject({ state: "cluster-off", cluster: "mini" });
    expect(situationOf(i(), live())).toMatchObject({ state: "nothing-running", files: [] });
    const files = [{ path: "compose.yaml", services: ["worker"], canStart: true }];
    expect(situationOf(i(), live({ files }))).toMatchObject({ state: "nothing-running", files, before: false });
    const sources = live({ clusters, engine: "shared", otherContainers: 3, finishedContainers: 1 }).sources;
    expect(notices(APP, sources).map((n) => n.id)).toEqual(["cluster-test", "shared", "finished"]);
  });

  it("does not offer to start a project from a hidden tab's old empty snapshot", () => {
    const files = [{ path: "compose.yaml", services: ["worker"], canStart: true }];
    expect(situationOf(i(), live({ files }, { trying: true }))).toMatchObject({ state: "helper-starting" });
    expect(situationOf(i(), live({ files }, { trying: true, app: APP }))).toBeUndefined();
  });

  it("offers the declared local cluster in the empty view and beside a running project", () => {
    const clusters = [
      { name: "other", context: "other", state: "off" as const },
      { name: "minikube", context: "profile", state: "off" as const, canStart: true },
      { name: "remote", context: "prod", state: "remote" as const },
    ];
    const empty = live({ clusters, engine: "none" });
    expect(situationOf(i(), empty)).toMatchObject({ state: "cluster-off", cluster: "minikube", canStart: true });
    const list = notices(APP, empty.sources);
    expect(list.map((n) => n.action)).toEqual([undefined, { id: "start-cluster", label: "Start minikube", name: "minikube" }]);
    expect(notices(APP, { ...empty.sources, helper: "failed" }).some((n) => n.action?.id === "start-cluster")).toBe(false);
  });

  it("distinguishes stopped profiles after their contexts have gone", () => {
    const profiles = ["mini", "other"].map((name) => ({ name, state: "off" as const, context: "", canStart: true, detail: "Cluster stopped" }));
    const groups = [{ id: "namespace", name: "search", kind: "kubernetes" as const, where: "mini" }];
    const list = notices({ ...APP, groups }, live({ clusters: profiles }).sources);
    expect(list.map((n) => n.id)).toEqual(["cluster-mini", "cluster-other"]);
    expect(list[0]).toMatchObject({ text: "Its workloads are shown as stopped.", action: { name: "mini" } });
    expect(list[1]).toMatchObject({ text: "What runs in it is missing here.", action: { name: "other" } });
  });

  it("shows startup progress from this window and from another viewer", () => {
    const cluster = { name: "edge", context: "kind-edge", state: "off" as const };
    const pending = live({ clusters: [{ ...cluster, detail: "connection refused" }] }, { busy: { "cluster-edge": "Starting cluster" } });
    expect(situationOf(i(), pending)).toMatchObject({ state: "cluster-starting", progress: expect.stringMatching(/Waiting/) });
    const started = live({ clusters: [{ ...cluster, starting: true, detail: "Starting nodes" }] });
    expect(situationOf(i(), started)).toEqual({ state: "cluster-starting", progress: "Starting nodes", cluster: "edge" });
    expect(notices(APP, started.sources)[0]).toMatchObject({ waiting: true, stays: true, text: "Starting nodes" });
    const first = live({ clusters: [{ ...cluster, starting: true, detail: "Starting edge…" }] });
    expect(notices(APP, first.sources)[0]).toMatchObject({ title: "Starting edge", text: expect.stringMatching(/Waiting/) });
    expect(situationOf(i(), first)).toMatchObject({ state: "cluster-starting", progress: expect.stringMatching(/Waiting/) });
  });
});

it("explains uncertain container ownership with or without native apps", () => {
  const detail = "Fleet could not tell which containers belong to this instance.";
  const current = live({ engine: "none", detail });
  expect(situationOf(i(), current)).toMatchObject({ state: "no-engine", detail });
  expect(notices(APP, current.sources)).toContainEqual(expect.objectContaining({ about: "engine", text: detail }));
});

it("explains read-only live remote clusters", () => {
  const detail = "Remote clusters are read-only.";
  const current = live({ clusters: [{ name: "shop", context: "dev", state: "on", detail }] });
  expect(notices(APP, current.sources)).toContainEqual(expect.objectContaining({ about: "cluster", text: detail }));
});

it("explains the limits of native processes without a container engine", () => {
  const native = { ...APP, nodes: APP.nodes.filter((n) => n.kind === "process") };
  expect(native.nodes.length).toBeGreaterThan(0);
  expect(notices(native, live({ engine: "none" }).sources)).toContainEqual(
    expect.objectContaining({ about: "engine", text: expect.stringMatching(/logs.*controls.*telemetry/i) }),
  );
});

it("explains shared engine limits even when no unrelated containers are running", () => {
  for (const otherContainers of [0, 1]) {
    expect(notices(APP, live({ engine: "shared", otherContainers }).sources)).toContainEqual(
      expect.objectContaining({ about: "engine", text: expect.stringMatching(/isolate.*telemetry/i) }),
    );
  }
  const hidden = notices(APP, live({ engine: "shared", otherContainers: 3 }).sources);
  expect(hidden.find((n) => n.id === "shared")?.text).toContain("3 containers are hidden");
});

it("explains how to make an unlabelled test container visible on a shared engine", () => {
  for (const telemetry of ["off", "none-seen"] as const) {
    const s = live({ engine: "shared", otherContainers: 1, telemetry }).sources;
    const detail = notices(APP, s).find((n) => n.id === "shared")?.text;
    expect(detail).toMatch(/bind.*host checkout/i);
    expect(detail).toMatch(/private engine/i);
  }
});

it("does not promise traffic lines on an engine where collection is unavailable", () => {
  const listener = APP.nodes.find((n) => n.kind === "process")!;
  const native = { ...APP, nodes: [listener, { ...listener, id: "process/8081" }], edges: [] };
  const shared = { ...APP, edges: [] };
  for (const [engine, app] of [["none", native], ["denied", native], ["shared", shared]] as const) {
    const current = live({ engine, telemetry: "none-seen" });
    const info = notices(app, current.sources);
    expect(info.map((n) => n.text).join(" ")).toMatch(/telemetry/i);
    expect(info.map((n) => n.text).join(" ")).not.toContain("A line appears");
    const missed = notices(app, { ...current.sources, missed: true, telemetryDetail: "The network changed." });
    expect(missed[0]?.text).toMatch(/missed.*network changed/);
    expect(notices(app, { ...current.sources, telemetry: "off" })).toContainEqual(expect.objectContaining({ id: "off" }));
  }
});
