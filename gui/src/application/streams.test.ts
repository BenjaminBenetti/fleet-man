import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { startBridge } from "../api/client";
import type * as Wire from "../api/proto.gen";
import { ApplicationWatch, recent } from "./streams";

// Exercise the real bridge client, including its cancellation and late replies.
interface Call { id: number; m: string; p: { method: string; request: Record<string, unknown> }; cancel?: boolean }
class Daemon {
  calls: Call[] = [];
  onopen?: () => void;
  onmessage?: (m: { data: string }) => void;
  send(message: string) { this.calls.push(JSON.parse(message)); }
  by(method: string) { return this.calls.filter((c) => c.p?.method === method); }
  get map() { return this.by("WatchApplication").at(-1)!; }
  log(id: string) { return this.by("ApplicationLogs").findLast((c) => c.p.request.node === id)!; }
  reply(c: Call, fields: object) { this.onmessage!({ data: JSON.stringify({ id: c.id, ...fields }) }); }
  frame(part: Partial<Wire.ApplicationFrame>, c = this.map) {
    this.reply(c, { ev: {
      groups: [], nodes: [], edges: [], removedGroups: [], removedNodes: [], removedEdges: [], snapshot: false, more: false, ...part,
    } });
  }
  fail(c: Call, code: string) { this.reply(c, { e: { code, message: "failed password=qa-stream-marker" } }); }
  cancelled(c: Call) { return this.calls.some((item) => item.cancel && item.id === c.id); }
  lines(c: Call, time: number, dropped = 0) {
    this.reply(c, { ev: { dropped, lines: [{ node: c.p.request.node, text: "line " + time, time: String(time), level: "info", cut: 0, previous: false, traceId: "" }] } });
  }
}

const ref = { fleet: "tools", instance: "box" };
const node = (id: string): Wire.AppNode => ({
  id, name: id, kind: "service", group: "shop", product: "", runtime: "", status: "running", reason: "", cause: "", image: "",
  ports: [], published: [], actions: ["logs", "stop", "restart"], since: "10000", restarts: 0,
  forwardable: [], corrected: false, actionToken: "",
});
const sources: Wire.AppSources = {
  telemetry: "", standIn: "", sampled: false, missed: false, telemetryDetail: "",
  engine: "own", helper: "ready", detail: "", user: "", socket: "", files: [], clusters: [], otherContainers: 0, finishedContainers: 0,
};
const picture = { snapshot: true, sources, nodes: [node("api"), node("worker")] };
let d: Daemon, w: ApplicationWatch, close: () => void;
beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("WebSocket", class extends Daemon { constructor() { super(); d = this; } });
  startBridge("ws://test").connect();
  d.onopen!();
  w = new ApplicationWatch(ref);
  close = w.attach(true);
});
afterEach(() => {
  close();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("a visible Application panel", () => {
  it("shows first listen, measured traffic and the remaining socket as complete watch updates", () => {
    const link = { id: "job", from: "api", to: "worker", source: "sockets", plumbing: false };
    const waiting = { ...sources, telemetry: "none-seen", standIn: "collector:4317", waiting: true, hasTraces: false };
    d.frame({ ...picture, sources: waiting, edges: [link] });
    const first = w.get();
    expect(first.sources).toMatchObject({ telemetry: "none-seen", waiting: true, hasTraces: false });
    expect(first.app.edges[0]!.rps).toBeUndefined();

    const measured = { ...link, source: "traces", rps: 4, errors: 0.25, p50: 10, p95: 1200 };
    d.frame({ more: true, edges: [measured] });
    expect(w.get()).toBe(first);
    d.frame({ sources: { ...waiting, telemetry: "receiving", waiting: false, hasTraces: true } });
    const current = w.get();
    expect(current.sources).toMatchObject({ telemetry: "receiving", waiting: false, hasTraces: true });
    expect(current.app.edges[0]).toMatchObject({ rps: 4, errors: 0.25, p50: 10, p95: 1200 });

    d.frame({ more: true, sources: { ...sources, telemetry: "off", waiting: false, hasTraces: true } });
    expect(w.get()).toBe(current);
    d.frame({ edges: [link] });
    expect(w.get().sources).toMatchObject({ telemetry: "off", standIn: undefined, hasTraces: true });
    expect(w.get().app.edges).toEqual([{ id: "job", from: "api", to: "worker", source: "sockets" }]);
    expect(d.by("SetApplicationTelemetry")).toHaveLength(0);
  });

  it("starts with just a watch and waits for its frames before changing the telemetry state", async () => {
    const enabled = { ...sources, telemetry: "receiving" };
    d.frame({ ...picture, sources: enabled });
    await w.setTelemetry(true);
    expect(d.calls.map((c) => c.p.method)).toEqual(["WatchApplication"]);
    const off = w.setTelemetry(false);
    await w.setTelemetry(false);
    expect(w.get().changingTelemetry).toBe(true);
    const [call] = d.by("SetApplicationTelemetry");
    expect(call!.p.request).toEqual({ ...ref, enabled: false });
    expect(d.by("SetApplicationTelemetry")).toHaveLength(1);
    d.reply(call!, { r: {} });
    await off;
    expect(w.get().changingTelemetry).toBe(false);
    expect(w.get().sources.telemetry).toBe("receiving");
    d.frame({ sources: { ...sources, telemetry: "off" } });
    const on = w.setTelemetry(true);
    const again = d.by("SetApplicationTelemetry")[1]!;
    expect(again.p.request).toEqual({ ...ref, enabled: true });
    d.fail(again, "PermissionDenied");
    await expect(on).rejects.toThrow();
    expect(w.get().changingTelemetry).toBe(false);
    expect(w.get().sources.telemetry).toBe("off");
  });

  it("leaves disabled, hidden and older daemons alone and never streams Docker logs for telemetry-only nodes", async () => {
    d.frame(picture);
    await w.setTelemetry(false);
    d.frame({ ...picture, nodes: [{ ...node("sdk"), actions: [], telemetry: true }, node("web")],
      sources: { ...sources, telemetry: "off" } });
    await w.setTelemetry(false);
    w.requestLogs(["sdk", "web"]);
    expect(w.get().logNodes).toEqual(["sdk", "web"]);
    expect(d.by("ApplicationLogs").map((c) => c.p.request.node)).toEqual(["web"]);
    close();
    await w.setTelemetry(true);
    expect(d.by("SetApplicationTelemetry")).toHaveLength(0);
  });

  it("cancels both streams, ignores late replies and waits for a fresh map on return", () => {
    const watch = d.map;
    expect(watch.p.request).toEqual({ ...ref, contexts: [] });
    d.frame(picture);
    w.requestLogs(["api"]);
    const logs = d.log("api");
    expect(logs.p.request).toMatchObject({ ...ref, follow: true, node: "api" });
    close();
    expect(d.cancelled(watch) && d.cancelled(logs)).toBe(true);
    expect(w.ready).toBe(false);
    d.frame({ snapshot: true }, watch);
    d.lines(logs, 5);
    vi.advanceTimersByTime(60_000);
    expect(w.get().app.nodes).toHaveLength(2);
    expect(w.get().logs).toHaveLength(0);
    expect(d.by("WatchApplication")).toHaveLength(1);
    close = w.attach(true);
    d.frame({ ...picture, more: true });
    expect(d.by("ApplicationLogs")).toHaveLength(1);
    d.frame({});
    expect(w.ready).toBe(true);
    expect(d.by("ApplicationLogs")).toHaveLength(2);
  });

  it("keeps the old picture through a helper failure and skips stale mutations", async () => {
    d.frame(picture);
    w.requestLogs(["worker"]);
    d.frame({ snapshot: true, sources: { ...sources, helper: "failed", detail: "disk full" } });
    expect(w.get().sources).toMatchObject({ helper: "failed", detail: "disk full" });
    expect(w.get().app.nodes).toHaveLength(2);
    expect(d.cancelled(d.log("worker"))).toBe(true);
    await w.act("stop", "worker");
    expect(d.by("ApplicationAction")).toHaveLength(0);
    w.refresh();
    d.frame(picture);
    expect(w.ready).toBe(true);
  });

  it("retries a lost stream, with no retry while covered or disconnected", async () => {
    d.frame(picture);
    d.fail(d.map, "Unavailable");
    await vi.advanceTimersByTimeAsync(20);
    expect(w.get().lost).toBeDefined();
    expect(w.get().app.nodes).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(1000);
    expect(d.by("WatchApplication")).toHaveLength(2);
    d.frame(picture);
    expect(w.get().lost).toBeUndefined();
    d.reply(d.map, { end: true });
    await vi.advanceTimersByTimeAsync(20);
    close();
    close = w.attach(false);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(d.by("WatchApplication")).toHaveLength(2);
    close();
    close = w.attach(true);
    expect(d.by("WatchApplication")).toHaveLength(3);
  });

  it("distinguishes an old daemon from a helper failure and does not retry forever", async () => {
    d.fail(d.map, "Unimplemented");
    await vi.advanceTimersByTimeAsync(60_000);
    expect(w.get().unsupported).toBe(true);
    expect(d.by("WatchApplication")).toHaveLength(1);
    w.refresh();
    d.fail(d.map, "PermissionDenied");
    await vi.advanceTimersByTimeAsync(60_000);
    expect(w.get().sources.helper).toBe("failed");
    expect(w.get().sources.detail).toContain("failed password=qa-stream-marker");
    expect(d.by("WatchApplication")).toHaveLength(2);
  });

  it("explains missing log support on a daemon with a working map", async () => {
    d.frame(picture);
    w.requestLogs(["api"]);
    d.fail(d.log("api"), "Unimplemented");
    await vi.advanceTimersByTimeAsync(60);
    expect(w.get().logError).toMatch(/does not support Application logs.*Update the Fleet daemon/);
    expect(w.ready).toBe(true);
  });

  it("lists remote contexts without using them until chosen, and can deselect", () => {
    d.frame({ ...picture, sources: { ...sources, clusters: [{ context: "staging", name: "Stage", state: "remote", detail: "", canStart: false, starting: false, actionToken: "" }] } });
    const first = d.map;
    expect(first.p.request.contexts).toEqual([]);
    w.toggleContext("staging");
    expect(d.cancelled(first)).toBe(true);
    expect(d.map.p.request.contexts).toEqual(["staging"]);
    w.toggleContext("staging");
    expect(d.map.p.request.contexts).toEqual([]);
  });

  it("sends actions only for advertised targets, once until the reply", async () => {
    d.frame(picture);
    await w.act("start", "api");
    await w.act("restart", "missing");
    const first = w.act("stop", "api");
    expect(w.get().busy).toEqual({ api: "Stopping" });
    await w.act("stop", "api");
    const [call] = d.by("ApplicationAction");
    expect(d.by("ApplicationAction")).toHaveLength(1);
    expect(call!.p.request).toEqual({ ...ref, action: "stop", target: "api" });
    d.reply(call!, { r: {} });
    await first;
    expect(w.get().busy).toEqual({});
    d.frame({
      groups: [{ id: "shop", kind: "compose", name: "shop", where: "", canForget: true }],
      sources: { ...sources, files: [{ path: "other/compose.yaml", services: [], canStart: true }] },
    });
    const jobs = [w.act("start-file", "other/compose.yaml"), w.act("forget", "shop")];
    for (const item of d.by("ApplicationAction").slice(1)) d.reply(item, { r: {} });
    await Promise.all(jobs);
    expect(d.by("ApplicationAction").map((c) => c.p.request.target)).toEqual(["api", "other/compose.yaml", "shop"]);
  });

  it("never stops a new workload under the same name after a confirmation", async () => {
    const api = { ...node("api"), actionToken: "first" };
    d.frame({ ...picture, nodes: [api] });
    d.frame({ nodes: [{ ...api, actionToken: "replacement" }] });
    await expect(w.act("stop", api.id, { actionToken: "first" })).rejects.toThrow(/workload changed/);
    expect(d.by("ApplicationAction")).toHaveLength(0);
    const current = w.act("restart", api.id, { actionToken: "replacement" });
    const [command] = d.by("ApplicationAction");
    expect(command!.p.request).toMatchObject({ target: api.id, actionToken: "replacement" });
    d.reply(command!, { r: {} });
    await current;
  });

  it("sets and clears a shared correction without changing the map ahead of the daemon", async () => {
    const api = { ...node("api"), actionToken: "first", actions: ["set-kind"] };
    d.frame({ ...picture, nodes: [api] });
    const set = w.act("set-kind", "api", { kind: "cache", product: "redis", actionToken: "first" });
    const [command] = d.by("ApplicationAction");
    expect(command!.p.request).toEqual({ ...ref, action: "set-kind", target: "api", kind: "cache", product: "redis", actionToken: "first" });
    d.reply(command!, { r: {} });
    await set;
    expect(w.get().app.nodes[0]!.kind).toBe("service");
    d.frame({ nodes: [{ ...api, corrected: true, product: "redis", kind: "cache" }] });
    expect(w.get().app.nodes[0]).toMatchObject({ corrected: true, product: "redis", kind: "cache" });
    const reset = w.act("set-kind", "api", { actionToken: "first" });
    const clear = d.by("ApplicationAction")[1]!;
    expect(clear.p.request).toEqual({ ...ref, action: "set-kind", target: "api", actionToken: "first" });
    d.reply(clear, { r: {} });
    await reset;
  });

  it("starts a stopped local cluster by name, only once and with its selected version", async () => {
    const local = { context: "kind-dev", name: "dev", state: "off", actionToken: "local", detail: "", canStart: true, starting: false };
    d.frame({ ...picture, sources: { ...sources, clusters: [local, { ...local, context: "remote", name: "prod", state: "remote" }] } });
    await w.act("start-cluster", "prod", { actionToken: "local" });
    await expect(w.act("start-cluster", "dev", { actionToken: "old" })).rejects.toThrow(/cluster changed/);
    const start = w.act("start-cluster", "dev", { actionToken: "local" });
    await w.act("start-cluster", "dev", { actionToken: "local" });
    expect(d.by("ApplicationAction")).toHaveLength(1);
    const [command] = d.by("ApplicationAction");
    expect(command!.p).toMatchObject({ timeoutMs: 300_000, request: { ...ref, action: "start-cluster", target: "dev", actionToken: "local" } });
    expect(w.get().busy).toEqual({ "cluster-dev": "Starting cluster" });
    d.fail(command!, "FailedPrecondition");
    await expect(start).rejects.toThrow();
    expect(w.get().busy).toEqual({});
  });
});

describe("internal port forwards", () => {
  const service = {
    ...node("api"), actionToken: "one", actions: ["forward"], ports: [80, 443, 8080], forwardable: [80, 443], published: [8080],
  };
  const frame = { ...picture, nodes: [service] };

  it("opens only an offered internal port, waits for the reply and releases it on request", async () => {
    d.frame(frame);
    for (const p of [-1, 0, 42, 8080, 65536]) await w.forward("api", p, "one");
    await expect(w.forward("api", 80, "other")).rejects.toThrow(/changed/);
    expect(d.by("ApplicationForward")).toHaveLength(0);
    const open = vi.fn();
    const done = w.forward("api", 80, "one", open);
    await w.forward("api", 80, "one", open);
    expect(w.get().forwards).toEqual([{ node: "api", port: 80 }]);
    expect(d.by("ApplicationForward")).toHaveLength(1);
    const call = d.by("ApplicationForward")[0]!;
    expect(call.p.request).toEqual({ ...ref, node: "api", port: 80, actionToken: "one" });
    expect(open).not.toHaveBeenCalled();
    d.reply(call, { ev: { port: 49701 } });
    d.reply(call, { ev: { port: 49702 } });
    expect(open).toHaveBeenCalledExactlyOnceWith(49701);
    expect(w.get().forwards).toEqual([{ node: "api", port: 80, instancePort: 49701 }]);
    w.closeForward("api", 80);
    expect(w.get().forwards).toEqual([]);
    expect(d.cancelled(call)).toBe(true);
    d.reply(call, { r: {} });
    await done;
  });

  it("cancels on replacement, removal and hiding, ignoring a late port from an earlier viewer", async () => {
    d.frame(frame);
    const open = vi.fn();
    for (const stop of [
      () => d.frame({ nodes: [{ ...service, actionToken: "two" }] }),
      () => d.frame({ removedNodes: ["api"] }),
      () => d.frame({ nodes: [{ ...service, actions: [] }] }),
      () => d.frame({ nodes: [{ ...service, status: "stopped" }] }),
      () => close(),
    ]) {
      d.frame(frame);
      const done = w.forward("api", 443, "one", open);
      const call = d.by("ApplicationForward").at(-1)!;
      stop();
      expect(d.cancelled(call)).toBe(true);
      d.reply(call, { ev: { port: 43120 } });
      d.reply(call, { r: {} });
      await done;
      expect(open).not.toHaveBeenCalled();
      expect(w.get().forwards).toEqual([]);
    }
  });

  it("clears only the ended forward and rejects a malformed loopback port", async () => {
    d.frame(frame);
    const open = vi.fn();
    const first = w.forward("api", 80, "one", open), second = w.forward("api", 443, "one", open);
    const [a, b] = d.by("ApplicationForward");
    d.reply(a!, { ev: { port: 65536 } });
    expect(d.cancelled(a!)).toBe(true);
    d.reply(a!, { r: {} });
    await expect(first).rejects.toThrow(/ended/);
    expect(open).not.toHaveBeenCalled();
    expect(w.get().forwards).toEqual([{ node: "api", port: 443 }]);
    d.fail(b!, "FailedPrecondition");
    await expect(second).rejects.toThrow();
    expect(w.get().forwards).toEqual([]);
  });
});

describe("log subscriptions", () => {
  it("keeps every log live for a 60-service project", () => {
    const ids = Array.from({ length: 60 }, (_, i) => String(i));
    d.frame({ snapshot: true, sources, nodes: ids.map(node) });
    w.requestLogs(ids);
    const open = d.by("ApplicationLogs");
    expect(open).toHaveLength(60);
    expect(open.every((c) => c.p.request.follow)).toBe(true);
    close();
    expect(open.every((c) => d.cancelled(c))).toBe(true);
  });

  it("releases long follows when a shared helper runs out of slots", async () => {
    const ids = Array.from({ length: 12 }, (_, i) => String(i));
    d.frame({ snapshot: true, sources, nodes: ids.map(node) });
    w.requestLogs(ids);
    const open = d.by("ApplicationLogs");
    d.fail(open.at(-1)!, "ResourceExhausted");
    await vi.advanceTimersByTimeAsync(1);
    expect(w.get().pollingLogs).toBe(true);
    expect(d.cancelled(open[0]!)).toBe(true);
    const reads = d.by("ApplicationLogs").slice(12);
    expect(reads).toHaveLength(8);
    expect(reads.every((c) => !c.p.request.follow)).toBe(true);
    close();
    expect(reads.every((c) => d.cancelled(c))).toBe(true);
  });

  it("reads all 96 tails with bounded concurrency, then resumes individual streams", async () => {
    const ids = Array.from({ length: 96 }, (_, i) => String(i));
    d.frame({ snapshot: true, sources, nodes: ids.map(node) });
    w.requestLogs(ids);
    let served = 0;
    const cycle = async (end: number) => {
      while (served < end) {
        const pending = d.by("ApplicationLogs").slice(served);
        expect(pending.length).toBeGreaterThan(0);
        expect(pending.length).toBeLessThanOrEqual(8);
        for (const c of pending) {
          expect(c.p.request.follow).toBe(false);
          d.lines(c, 12);
          d.reply(c, { end: true });
          served++;
        }
        await vi.advanceTimersByTimeAsync(1);
      }
    };
    await cycle(96);
    const first = w.get().logs;
    expect(new Set(first.map((l) => l.node))).toEqual(new Set(ids));
    expect(w.get().pollingLogs).toBe(true);
    d.frame({ nodes: [node("1")] });
    expect(d.by("ApplicationLogs")).toHaveLength(96);
    await vi.advanceTimersByTimeAsync(3000);
    await cycle(192);
    expect(w.get().logs[0]).toBe(first[0]);
    await vi.advanceTimersByTimeAsync(3000);
    const last = d.by("ApplicationLogs").slice(192);
    w.requestLogs(["1"]);
    expect(last.every((c) => d.cancelled(c))).toBe(true);
    expect(d.log("1").p.request.follow).toBe(true);
    expect(w.get().pollingLogs).toBe(false);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(d.by("ApplicationLogs")).toHaveLength(201);
  });

  it("discards only the replaced workload's displayed and in-flight tails in a large project", async () => {
    const ids = Array.from({ length: 65 }, (_, i) => String(i));
    const first = { ...node("0"), actionToken: "old" };
    d.frame({ snapshot: true, sources, nodes: [first, ...ids.slice(1).map(node)] });
    w.requestLogs(ids);
    const finish = async (start: number) => {
      for (let i = start; i < start + ids.length; i += 8) {
        const batch = d.by("ApplicationLogs").slice(i);
        expect(batch).toHaveLength(Math.min(start + ids.length - i, 8));
        for (const read of batch) {
          d.lines(read, start + 1);
          d.reply(read, { end: true });
        }
        await vi.advanceTimersByTimeAsync(0);
      }
    };
    await finish(0);
    expect(w.get().logs).toHaveLength(65);
    await vi.advanceTimersByTimeAsync(3_000);
    const old = d.log("0");
    d.lines(old, 20);
    d.frame({ nodes: [{ ...first, actionToken: "new" }] });
    expect(w.get().logs.some((l) => l.node === "0")).toBe(false);
    expect(d.cancelled(old)).toBe(true);
    expect(d.cancelled(d.log("1"))).toBe(false);
    await finish(65);
    expect(w.get().logs.map((l) => l.node)).toEqual(ids.slice(1));
    await vi.advanceTimersByTimeAsync(3_000);
    await finish(130);
    expect(w.get().logs.find((l) => l.node === "0")?.time).toBe(131);
  });

  it("leaves the empty state visible while following a quiet container", () => {
    d.frame(picture);
    w.requestLogs(["api"]);
    expect(w.get().loadingLogs).toBe(true);
    vi.advanceTimersByTime(2000);
    expect(w.get().loadingLogs).toBe(false);
    d.lines(d.log("api"), 60);
    vi.advanceTimersByTime(60);
    expect(w.get().logs[0]?.time).toBe(60);
  });

  it("clears Docker errors and poll state when the next log is from the SDK only", async () => {
    const ids = Array.from({ length: 65 }, (_, i) => String(i));
    d.frame({ ...picture, nodes: [...ids.map(node), { ...node("sdk"), actions: [], telemetry: true }] });
    w.requestLogs(["0"]);
    d.lines(d.log("0"), 1, 3);
    d.fail(d.log("0"), "NotFound");
    await vi.advanceTimersByTimeAsync(60);
    expect(w.get().logError).toBeDefined();
    w.requestLogs([]);
    w.requestLogs(["sdk"]);
    expect(w.get()).toMatchObject({ logError: undefined, droppedLogs: 0, logs: [], loadingLogs: false });
    w.requestLogs(ids);
    const poll = d.by("ApplicationLogs").slice(1);
    expect(poll).toHaveLength(8);
    w.requestLogs(["sdk"]);
    expect(poll.every((c) => d.cancelled(c))).toBe(true);
    expect(w.get()).toMatchObject({ pollingLogs: false, loadingLogs: false });
  });

  it("counts skipped incoming lines by size and number, without counting normal history eviction", () => {
    d.frame(picture);
    w.requestLogs(["api"]);
    const stream = d.log("api");
    let time = 0;
    function burst(count: number, length: number) {
      const text = "x".repeat(length);
      for (let i = 0; i < count; i += 100) {
        const lines = Array.from({ length: 100 }, () => ({ node: "api", text, time: String(++time), level: "info" }));
        d.reply(stream, { ev: { lines, dropped: i === 0 ? 2 : 0 } });
      }
      vi.advanceTimersByTime(60);
    }
    burst(4100, 5);
    expect(w.get().logs[0]?.time).toBe(101);
    expect(w.get().droppedLogs).toBe(102);
    d.lines(stream, ++time);
    vi.advanceTimersByTime(60);
    expect(w.get().droppedLogs).toBe(102);
    burst(1100, 2000);
    expect(w.get().logs).toHaveLength(1000);
    expect(w.get().logs.at(-1)?.time).toBe(time);
    expect(w.get().droppedLogs).toBe(204);
  });

  it("batches, sorts and bounds lines and reports drops and stream errors", async () => {
    d.frame(picture);
    w.requestLogs(["api", "worker", "other"]);
    expect(d.by("ApplicationLogs")).toHaveLength(2);
    d.lines(d.log("worker"), 90);
    d.lines(d.log("api"), 75, 4);
    expect(w.get().logs).toEqual([]);
    vi.advanceTimersByTime(60);
    expect(w.get().droppedLogs).toBe(4);
    expect(w.get().logs.map((l) => l.time)).toEqual([75, 90]);
    d.fail(d.log("api"), "NotFound");
    await vi.advanceTimersByTimeAsync(100);
    expect(w.get().logError).toContain("api");
    expect(w.get().logError).toContain("failed password=qa-stream-marker");
    w.retryLogs();
    expect(w.get().logError).toBeUndefined();
    const lines = Array.from({ length: 5000 }, (_, time) => ({ ...w.get().logs[0]!, time }));
    expect(recent(lines)[0]!.time).toBe(1000);
    expect(recent(lines.map((l) => ({ ...l, text: "a".repeat(1000) })))).toHaveLength(2000);
  });

  it("keeps the other stream on a scope change and reattaches after a restart", async () => {
    d.frame(picture);
    w.requestLogs(["api", "worker"]);
    const api = d.log("api"), worker = d.log("worker");
    d.lines(api, 10);
    d.lines(worker, 20);
    vi.advanceTimersByTime(60);
    w.requestLogs(["worker"]);
    expect(d.cancelled(api)).toBe(true);
    expect(d.cancelled(worker)).toBe(false);
    d.frame({ nodes: [{ ...node("worker"), cpu: 5 }] });
    expect(d.log("worker")).toBe(worker);
    d.reply(worker, { end: true });
    await vi.advanceTimersByTimeAsync(80);
    d.frame({ nodes: [{ ...node("worker"), since: "30000" }] });
    expect(d.log("worker")).not.toBe(worker);
    d.lines(d.log("worker"), 30);
    vi.advanceTimersByTime(60);
    expect(w.get().logs.map((l) => l.time)).toEqual([30]);
    w.requestLogs([]);
    expect(d.cancelled(d.log("worker"))).toBe(true);
  });

  it("replaces a pending tail when a restart and its first lines arrive in the same batch", () => {
    d.frame(picture);
    w.requestLogs(["api", "worker"]);
    const before = d.log("worker");
    d.lines(d.log("api"), 10);
    // The helper can already be following the new pod when the map catches up.
    d.lines(before, 20);
    d.lines(before, 21);
    d.frame({ nodes: [{ ...node("worker"), restarts: 1 }] });
    const fresh = d.log("worker");
    expect(fresh).not.toBe(before);
    d.lines(fresh, 20);
    d.lines(fresh, 21);
    // Repeated lines in the same stream must remain distinct.
    d.lines(fresh, 21);
    vi.advanceTimersByTime(60);
    expect(w.get().logs.map((l) => l.time)).toEqual([10, 20, 21, 21]);
  });

  it("reads a fresh tail when a manual restart changes the target but not Docker's restart count", () => {
    const api = { ...node("api"), actionToken: "first" };
    d.frame({ ...picture, nodes: [api, node("worker")] });
    w.requestLogs(["api", "worker"]);
    const before = d.log("api"), worker = d.log("worker");
    d.lines(before, 10);
    d.lines(worker, 20);
    vi.advanceTimersByTime(60);
    d.frame({ nodes: [{ ...api, actionToken: "second", since: "20000" }] });
    const fresh = d.log("api");
    expect(d.cancelled(before)).toBe(true);
    expect(fresh).not.toBe(before);
    expect(d.log("worker")).toBe(worker);
    d.lines(before, 25);
    d.reply(fresh, { ev: { dropped: 0, lines: [
      { node: "api", text: "line 10", time: "10", level: "info", previous: true },
      { node: "api", text: "new run", time: "30", level: "info" },
    ] } });
    vi.advanceTimersByTime(60);
    expect(w.get().logs.map((l) => [l.time, !!l.previous])).toEqual([[10, true], [20, false], [30, false]]);
  });

  it("does not pass off the old tail as output of a quiet replacement", () => {
    d.frame(picture);
    w.requestLogs(["api"]);
    d.lines(d.log("api"), 10);
    vi.advanceTimersByTime(60);
    d.frame({ nodes: [{ ...node("api"), restarts: 1 }] });
    vi.advanceTimersByTime(2000);
    expect(w.get().loadingLogs).toBe(false);
    expect(w.get().logs).toEqual([]);
  });
});
