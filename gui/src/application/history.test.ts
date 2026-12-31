import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { startBridge } from "../api/client";
import type { AppTrace } from "../api/proto.gen";
import { callsOn } from "./detail/lib/spans";
import { History, mergeLogs, readPage } from "./history";
import type { LogLine } from "./model";

const ref = { fleet: "tools", instance: "shop" };
const trace = (id: string, moreSpans = false, span = "1"): AppTrace => ({
  id, name: "checkout", time: "1000", error: false, duration: 4, moreSpans,
  spans: [{ id: span, parent: "", name: "work", node: "api", kind: "server", start: 0, duration: 3, attributes: {}, peer: "", error: "" }],
});
const line = (time: number): LogLine => ({ time, node: "api", level: "info", text: "ok", traceId: "a" });
interface Call { id: number; p: { method: string; request: object }; cancel?: boolean }
let calls: Call[], socket: WebSocket;
const reply = async (i: number, page: object) => {
  socket.onmessage!.call(socket, { data: JSON.stringify({ id: calls[i]!.id, r: { traces: [], lines: [], nextCursor: "", ...page } }) } as MessageEvent);
  await vi.advanceTimersByTimeAsync(0);
};
const reject = async (i: number, code: string, message: string) => {
  socket.onmessage!.call(socket, { data: JSON.stringify({ id: calls[i]!.id, e: { code, message } }) } as MessageEvent);
  await vi.advanceTimersByTimeAsync(0);
};
beforeEach(() => {
  vi.useFakeTimers();
  calls = [];
  vi.stubGlobal("WebSocket", class {
    constructor() { socket = this as unknown as WebSocket; }
    send(message: string) { calls.push(JSON.parse(message)); }
  });
  startBridge("ws://test").connect();
  socket.onopen!(new Event("open"));
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("retained application telemetry", () => {
  it("keeps complete scope counts with the page, including zero and an old daemon's missing counts", async () => {
    const history = new History(ref, { errorsOnly: true, nodes: ["api"] });
    const stop = history.start();
    await reply(0, { traces: [trace("a")], nextCursor: "more", totalTraces: 41, failedTraces: 12, matchingTraces: 8 });
    expect(history.get().counts).toEqual({ total: 41, failed: 12, matching: 8 });
    await vi.advanceTimersByTimeAsync(2000);
    await reply(1, { totalTraces: 3, failedTraces: 0, matchingTraces: 0 });
    expect(history.get().counts).toEqual({ total: 3, failed: 0, matching: 0 });
    await vi.advanceTimersByTimeAsync(2000);
    await reply(2, {});
    expect(history.get().counts).toBeUndefined();
    stop();
  });

  it("explains missing history calls on a remote with a working map", async () => {
    const history = new History(ref, {});
    const stop = history.start();
    await reject(0, "Unimplemented", "unknown method QueryApplicationTelemetry");
    expect(history.get().error).toMatch(/does not support Application telemetry.*Update the Fleet daemon/);
    stop();
  });

  it("uses the daemon for filtering and keeps a list cursor separate from a span cursor", async () => {
    const query = { nodes: ["api"], text: "cart", slowest: true, errorsOnly: true };
    const history = new History(ref, query);
    const stop = history.start();
    await vi.advanceTimersByTimeAsync(180);
    expect(calls[0]!.p).toMatchObject({ method: "QueryApplicationTelemetry", request: { ...ref, ...query } });
    expect(calls[0]!.p).not.toHaveProperty("signal");
    await reply(0, { traces: [trace("a", true)], nextCursor: "older" });
    expect(history.get().traces[0]?.moreSpans).toBe(true);
    history.get().more!();
    expect(calls[1]!.p.request).toMatchObject({ ...query, cursor: "older" });
    await reply(1, { traces: [trace("b")] });
    await vi.advanceTimersByTimeAsync(2_000);
    await reply(2, { traces: [trace("c"), trace("a")], nextCursor: "newer" });
    expect(history.get().traces.map((t) => t.id)).toEqual(["c", "a", "b"]);
    expect(history.get().more).toBeUndefined();
    stop();
  });

  it("finds a call beyond a trace preview without losing the connection's list cursor", async () => {
    const history = new History(ref, { kind: "calls", nodes: ["db"] });
    const stop = history.start();
    expect(calls[0]!.p.request).toMatchObject({ kind: "traces", nodes: ["db"] });
    const preview = { traces: [trace("a", true)], nextCursor: "older" };
    await reply(0, preview);
    expect(calls[1]!.p.request).toMatchObject({ kind: "traces", traceId: "a" });
    await reply(1, { traces: preview.traces, nextCursor: "spans" });
    expect(calls[2]!.p.request).toMatchObject({ traceId: "a", cursor: "spans" });
    const end = trace("a", false, "2");
    Object.assign(end.spans[0]!, { parent: "1", kind: "client", peer: "db" });
    await reply(2, { traces: [end] });
    const edge = { id: "api-db", from: "api", to: "db", source: "traces" as const };
    expect(callsOn(edge, history.get().traces)).toMatchObject([{ span: { id: "2" } }]);
    await vi.advanceTimersByTimeAsync(2_000);
    await reply(3, preview);
    expect(calls).toHaveLength(4); // Don't download the same old trace on every refresh.
    history.get().more!();
    expect(calls[4]!.p.request).toMatchObject({ cursor: "older", nodes: ["db"] });
    await reply(4, { traces: [trace("b")] });
    expect(history.get().traces.map((t) => t.id)).toEqual(["a", "b"]);
    stop();
  });

  it("refreshes a large call when a late span supersedes a provisional caller", async () => {
    const history = new History(ref, { kind: "calls", nodes: ["api"] });
    const stop = history.start();
    const preview = trace("a", true);
    Object.assign(preview.spans[0]!, { parent: "2", caller: "gateway" });
    await reply(0, { traces: [preview] });
    const end = trace("a", false, "3").spans[0]!;
    await reply(1, { traces: [{ ...preview, moreSpans: false, spans: [...preview.spans, end] }] });
    expect(history.get().traces[0]!.spans[0]!.caller).toBe("gateway");
    await vi.advanceTimersByTimeAsync(2000);
    const revised = { ...preview.spans[0]!, caller: undefined };
    await reply(2, { traces: [{ ...preview, spans: [revised] }] });
    expect(calls[3]?.p.request).toMatchObject({ traceId: "a" });
    await reply(3, { traces: [{ ...trace("a"), spans: [revised, trace("a", false, "2").spans[0]!, end] }] });
    expect(history.get().traces[0]!.spans[0]!.caller).toBeUndefined();
    stop();
  });

  it("restarts a span cursor when a root arrives before the first page", async () => {
    const history = new History(ref, { traceId: "a" });
    const stop = history.start();
    await reply(0, { traces: [trace("a", true)], nextCursor: "part2" });
    expect(history.get().loading).toBe(true);
    expect(history.get().traces).toEqual([]);
    expect(calls[1]!.p.request).toMatchObject({ traceId: "a", cursor: "part2" });
    const revised = { ...trace("a", false, "2"), time: "999", duration: 5 };
    await reply(1, { traces: [revised] });
    // The cursor only returns spans later than the last one on page 1.
    expect(history.get().traces).toEqual([]);
    expect(calls[2]!.p.request).not.toHaveProperty("cursor");
    const root = trace("a", true, "root").spans[0]!;
    await reply(2, { traces: [{ ...revised, spans: [root, { ...trace("a").spans[0]!, start: 1 }], moreSpans: true }], nextCursor: "part2" });
    await reply(3, { traces: [{ ...revised, spans: [{ ...revised.spans[0]!, start: 2 }] }] });
    expect(history.get().traces[0]).toMatchObject({
      time: 999, duration: 5, moreSpans: false, spans: [{ id: "root", start: 0 }, { id: "1", start: 1 }, { id: "2", start: 2 }],
    });
    await vi.advanceTimersByTimeAsync(20_000);
    expect(calls).toHaveLength(4);
    stop();
  });

  it("does not paint an incomplete trace if its remaining spans have expired", async () => {
    const request = readPage(ref, { traceId: "a" }, new AbortController().signal);
    await reply(0, { traces: [trace("a", true)], nextCursor: "spans" });
    await reply(1, {});
    expect((await request).traces).toEqual([]);
  });

  it("starts over when the daemon rejects a continuation after a late span", async () => {
    const traceId = "a".repeat(32);
    const history = new History(ref, { traceId });
    const stop = history.start();
    await reply(0, { traces: [trace(traceId, true)], nextCursor: "part2" });
    await reject(1, "InvalidArgument", "The trace changed or expired. Query it again without a cursor.");
    expect(calls[2]?.p.request).toMatchObject({ traceId });
    expect(calls[2]!.p.request).not.toHaveProperty("cursor");
    await reply(2, { traces: [trace(traceId, false, "new")] });
    expect(history.get().error).toBeUndefined();
    expect(history.get().traces[0]?.spans.map((s) => s.id)).toEqual(["new"]);
    stop();
  });

  it("bounds retries when the trace keeps changing during every read", async () => {
    const history = new History(ref, { traceId: "a" });
    const stop = history.start();
    for (let i = 0; i < 6; i += 2) {
      await reply(i, { traces: [trace("a", true)], nextCursor: "spans" });
      await reply(i + 1, { traces: [{ ...trace("a"), name: "revised" }] });
    }
    await vi.advanceTimersByTimeAsync(10_000);
    expect(calls).toHaveLength(6);
    expect(history.get()).toMatchObject({ traces: [], loading: false, error: expect.stringContaining("still changing") });
    stop();
  });

  it("cancels current and pending requests while hidden and ignores late results", async () => {
    const history = new History(ref, {});
    const first = history.start();
    first();
    expect(calls[1]).toEqual({ id: calls[0]!.id, cancel: true });
    const stop = history.start();
    await reply(2, { traces: [trace("a")] });
    await reply(0, { traces: [trace("b")] });
    stop();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(calls).toHaveLength(3);
    expect(history.get().traces[0]!.id).toBe("a");
    new History(ref, { text: "pending" }).start()();
    await vi.advanceTimersByTimeAsync(5_000);
    expect(calls).toHaveLength(3);
  });

  it("marks the previous answer as loading again until a resumed query finishes", async () => {
    const history = new History(ref, {});
    const first = history.start();
    await reply(0, {});
    first();
    const second = history.start();
    expect(history.get()).toMatchObject({ loading: true, fetching: true });
    await reply(1, { traces: [trace("a")], nextCursor: "more" });
    expect(history.get()).toMatchObject({ loading: false, fetching: false });
    second();
    const third = history.start();
    expect(history.get()).toMatchObject({ loading: true, fetching: true, traces: [{ id: "a" }] });
    history.get().more?.();
    expect(calls).toHaveLength(3);
    await reply(2, { traces: [trace("b")] });
    expect(history.get()).toMatchObject({ loading: false, fetching: false, traces: [{ id: "b" }] });
    third();
  });

  it("reads retained traces and pages once while off, then resumes live updates", async () => {
    const history = new History(ref, {});
    const stop = history.start(false);
    await reply(0, { traces: [trace("a")], nextCursor: "older" });
    history.get().more!();
    await reply(1, { traces: [trace("b")] });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(calls).toHaveLength(2);
    expect(history.get().traces.map((t) => t.id)).toEqual(["a", "b"]);
    stop();
    const resume = history.start(true);
    await reply(2, { traces: [trace("c"), trace("a")] });
    await vi.advanceTimersByTimeAsync(2000);
    expect(calls).toHaveLength(4);
    resume();
  });

  it("retrieves the trace when its console line preceded the span batch", async () => {
    const history = new History(ref, { traceId: "a" });
    const stop = history.start();
    await reply(0, {});
    expect(history.get().loading).toBe(true);
    await vi.advanceTimersByTimeAsync(2_000);
    await reply(1, { traces: [trace("a")] });
    expect(history.get().loading).toBe(false);
    expect(history.get().traces[0]!.id).toBe("a");
    stop();
  });

  it("stops waiting for a trace that has left the history", async () => {
    const history = new History(ref, { traceId: "a" });
    const stop = history.start();
    for (let i = 0; i < 4; i++) {
      await reply(i, {});
      await vi.advanceTimersByTimeAsync(2_000);
    }
    expect(calls).toHaveLength(4);
    expect(history.get()).toMatchObject({ loading: false, traces: [] });
    stop();
  });

  it("fills in a fresh trace when the remaining services flush their spans later", async () => {
    const history = new History(ref, { traceId: "a" });
    const stop = history.start();
    const child = { ...trace("a", false, "child"), time: String(Date.now()) };
    await reply(0, { traces: [child] });
    expect(history.get().traces[0]!.spans).toHaveLength(1);
    const complete = { ...child, spans: [...trace("a").spans, ...child.spans] };
    for (let i = 1; i < 4; i++) {
      await vi.advanceTimersByTimeAsync(2_000);
      await reply(i, { traces: [complete] });
    }
    expect(history.get().traces[0]!.spans).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(20_000);
    expect(calls).toHaveLength(4);
    stop();
  });

  it("honours Load more during a background refresh", async () => {
    const history = new History(ref, {});
    const stop = history.start();
    await reply(0, { traces: [trace("a")], nextCursor: "older" });
    await vi.advanceTimersByTimeAsync(2_000);
    history.get().more!();
    expect(calls[2]).toEqual({ id: calls[1]!.id, cancel: true });
    expect(calls[3]!.p.request).toMatchObject({ cursor: "older" });
    await reply(3, { traces: [trace("b")] });
    await reply(1, { traces: [trace("c")] });
    expect(history.get().traces.map((t) => t.id)).toEqual(["a", "b"]);
    stop();
  });

  it("keeps the opener's page while reading a trace, then resumes quiet refreshes", async () => {
    const history = new History(ref, {});
    const stop = history.start();
    await reply(0, { traces: [trace("b")], nextCursor: "older" });
    history.get().more!();
    await reply(1, { traces: [trace("a")] });
    stop();
    const reading = history.start(true, true);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(calls).toHaveLength(2);
    reading();
    const back = history.start();
    expect(history.get().traces.map((t) => t.id)).toEqual(["b", "a"]);
    expect(history.get().fetching).toBe(false);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(calls).toHaveLength(3);
    await reply(2, { traces: [trace("c")], nextCursor: "next" });
    expect(history.get().traces.map((t) => t.id)).toEqual(["c"]);
    expect(history.get().more).toBeDefined();
    back();
  });

  it("drops loaded pages and their cursor when the retained history expires", async () => {
    const history = new History(ref, {});
    const stop = history.start();
    await reply(0, { traces: [trace("a")], nextCursor: "older" });
    history.get().more!();
    await reply(1, { traces: [trace("b")], nextCursor: "oldest" });
    await vi.advanceTimersByTimeAsync(2000);
    await reply(2, { totalTraces: 0, matchingTraces: 0, failedTraces: 0 });
    expect(history.get()).toMatchObject({ traces: [], counts: { matching: 0 }, more: undefined });
    await vi.advanceTimersByTimeAsync(2000);
    await reply(3, { traces: [trace("c")], nextCursor: "fresh" });
    history.get().more!();
    expect(calls[4]!.p.request).toMatchObject({ cursor: "fresh" });
    stop();
  });

  it("can reach the next page when new traces no longer overlap the ones loaded before", async () => {
    const history = new History(ref, {});
    const stop = history.start();
    await reply(0, { traces: [trace("a")], nextCursor: "older" });
    history.get().more!();
    await reply(1, { traces: [trace("b")] });
    await vi.advanceTimersByTimeAsync(2000);
    await reply(2, { traces: [trace("d")], nextCursor: "c", totalTraces: 4, matchingTraces: 4, failedTraces: 0 });
    expect(history.get().more).toBeDefined();
    history.get().more!();
    expect(calls[3]!.p.request).toMatchObject({ cursor: "c" });
    await reply(3, { traces: [trace("c")], nextCursor: "a" });
    expect(history.get().traces.slice(0, 2).map((t) => t.id)).toEqual(["d", "c"]);
    stop();
  });

  it("removes Load more when eviction leaves exactly the pages still on screen", async () => {
    const history = new History(ref, {});
    const stop = history.start();
    await reply(0, { traces: [trace("a")], nextCursor: "older" });
    history.get().more!();
    await reply(1, { traces: [trace("b")], nextCursor: "oldest" });
    await vi.advanceTimersByTimeAsync(2000);
    await reply(2, { traces: [trace("a")], nextCursor: "older", totalTraces: 2, matchingTraces: 2, failedTraces: 0 });
    expect(history.get().traces.map((t) => t.id)).toEqual(["a", "b"]);
    expect(history.get().more).toBeUndefined();
    stop();
  });

  it("retries a transient page failure but starts a fresh list on an expired cursor", async () => {
    const history = new History(ref, { nodes: ["api"], errorsOnly: true });
    const stop = history.start();
    await reply(0, { traces: [trace("a")], nextCursor: "older" });
    history.get().more!();
    await reply(1, { traces: [trace("b")], nextCursor: "oldest" });
    history.get().more!();
    await reject(2, "Unavailable", "Disconnected");
    expect(history.get().error).toBe("Disconnected");
    history.get().retry();
    expect(calls[3]?.p.request).toMatchObject({ cursor: "oldest" });
    await reject(3, "InvalidArgument", "Invalid or expired telemetry cursor. Run the query again.");
    expect(calls[4]?.p.request).toMatchObject({ nodes: ["api"], errorsOnly: true });
    expect(calls[4]!.p.request).not.toHaveProperty("cursor");
    await reply(4, { traces: [trace("a")], nextCursor: "fresh" });
    expect(history.get().traces.map((t) => t.id)).toEqual(["a"]);
    history.get().more!();
    expect(calls[5]?.p.request).toMatchObject({ cursor: "fresh" });
    stop();
  });

  it("retires a rejected cursor even if the fresh query also fails", async () => {
    const history = new History(ref, {});
    const stop = history.start();
    await reply(0, { traces: [trace("a")], nextCursor: "old" });
    history.get().more!();
    await reject(1, "InvalidArgument", "Expired cursor");
    await reject(2, "InvalidArgument", "Bad filter");
    expect(calls).toHaveLength(3);
    expect(history.get().error).toBe("Bad filter");
    expect(history.get().more).toBeUndefined();
    history.get().retry();
    expect(calls[3]!.p.request).not.toHaveProperty("cursor");
    stop();
  });

  it("reads trace logs in time order, retaining repeated lines but removing overlapping live copies", async () => {
    const request = readPage(ref, { kind: "logs", traceId: "a", since: 1, until: 5 }, new AbortController().signal);
    expect(calls[0]!.p.request).toMatchObject({ kind: "logs", traceId: "a", since: "1", until: "5" });
    await reply(0, { lines: [line(4), line(3)], nextCursor: "before" });
    await reply(1, { lines: [line(3), line(1)] });
    const { lines } = await request;
    expect(lines.map((l) => l.time)).toEqual([1, 3, 3, 4]);
    const live = [{ ...line(3), previous: true }, line(4), line(4)];
    const merged = mergeLogs(live, lines);
    expect(merged.map((l) => l.time)).toEqual([1, 3, 3, 4, 4]);
    expect(merged[1]).toBe(live[0]);
    expect(mergeLogs(live, [line(3)])).toBe(live);
  });

  it("preserves paused log anchors as new SDK lines arrive, even with repeated messages", async () => {
    const history = new History(ref, { kind: "logs" });
    const stop = history.start();
    const first = [line(2), line(2), line(1)];
    await reply(0, { lines: first });
    const before = history.get().lines;
    await vi.advanceTimersByTimeAsync(2_000);
    await reply(1, { lines: first });
    expect(history.get().lines).toBe(before);
    await vi.advanceTimersByTimeAsync(2_000);
    await reply(2, { lines: [line(3), line(2), line(2)] });
    expect(history.get().lines[0]).toBe(before[1]);
    expect(history.get().lines[1]).toBe(before[2]);
    expect(history.get().lines[2]).not.toBe(before[2]);
    stop();
  });

  it("stops a non-progressing cursor, reports the problem and can retry", async () => {
    const history = new History(ref, { traceId: "a" });
    const stop = history.start();
    await reply(0, { traces: [trace("a", true)], nextCursor: "stuck" });
    await reply(1, { traces: [trace("a", true)], nextCursor: "stuck" });
    expect(history.get().error).toContain("rest of this trace");
    history.get().retry();
    expect(history.get()).toMatchObject({ loading: true, fetching: true });
    await reply(2, { traces: [trace("a")] });
    expect(history.get().error).toBeUndefined();
    expect(history.get().traces).toHaveLength(1);
    stop();
  });
});
