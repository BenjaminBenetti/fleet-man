import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterAll, afterEach, describe, expect, it, vi } from "vitest";
import * as history from "../history";
import type { App, AppEdge, AppNode, Sources, Trace } from "../model";
import { DetailProvider, type Detail as Data } from "./context";
import { Detail, type DetailProps } from "./Detail";
import { traceQuery } from "./Traces";
import { TraceView, type TraceTab } from "./Waterfall";

// The UI store and host read these on import. Rendering the real controls
// without a browser exercises the display rules, without starting any streams.
vi.hoisted(() => {
  vi.stubGlobal("window", {});
  vi.stubGlobal("document", {});
});
afterAll(() => vi.unstubAllGlobals());

const api: AppNode = {
  id: "api", name: "api", group: "g", status: "running", kind: "service",
  ports: [8000, 18080], published: [18080], actions: ["restart", "stop", "shell", "logs"],
};
const db: AppNode = { id: "db", name: "db", group: "g", status: "stopped", kind: "database", product: "postgresql", exitCode: 0, actions: ["start"] };
const app: App = {
  groups: [{ id: "g", name: "shop", kind: "compose", where: "compose.yaml" }],
  nodes: [api, db],
  edges: [{ id: "dependency", from: api.id, to: db.id, source: "declared" }],
};
const noop = () => {};
function render({ traces, ...overrides }: Partial<DetailProps> & { traces?: readonly Trace[] } = {}) {
  const props: DetailProps = {
    app, logs: [], selection: { type: "node", id: api.id }, onSelect: noop, onClose: noop,
    actions: {
      can(id, action, port) {
        const node = props.app.nodes.find((n) => n.id === id);
        return !!(action === "openPort" && port ? node?.published?.includes(port) : node?.actions?.includes(action));
      },
      start: noop, stop: noop, restart: noop, shell: noop, openPort: noop, forget: noop,
    },
    sources: traces ? receiving : undefined, ...overrides,
  };
  const result = traces && vi.spyOn(history, "useHistory").mockImplementation((q) => ({
    traces: q && q.kind !== "logs" ? traces : [], lines: [], loading: false, fetching: false, retry: noop,
  }));
  try { return renderToStaticMarkup(createElement(Detail, props)); }
  finally { result?.mockRestore(); }
}

describe("Application details", () => {
  it("offers only advertised actions and the published web port", () => {
    const html = render();
    expect(html).toContain("Restart");
    expect(html).toContain("Shell");
    expect(html).toContain("Logs");
    expect(html).toContain("Depends on");
    expect(html).not.toContain('aria-label="Start"');
    expect(html.match(/Open in browser/g)).toHaveLength(1);
    expect(html).not.toMatch(/traces|telemetry|call rate/i);
  });
  it("a stopped container with no log can still start and has an exit code of zero", () => {
    const html = render({ selection: { type: "node", id: "db" } });
    expect(html).toContain("Required by");
    expect(html).toContain('aria-label="Start"');
    expect(html).toContain("Exit code</dt><dd>0");
    expect(html).not.toMatch(/Logs|Restart|Shell/);
  });
  it("dates a scale to zero from the daemon's timestamp and freezes the age on disconnect", () => {
    const since = 1_800_000_000_000;
    const scaled: App = {
      groups: [{ id: "g", name: "search", kind: "kubernetes", where: "minikube" }],
      nodes: [{ ...api, status: "stopped", actions: ["start"], replicas: { ready: 0, want: 0 }, since }],
      edges: [],
    };
    const now = since + 120_000;
    const live = render({ app: scaled, now });
    expect(live).toContain("0 of 0 ready");
    expect(live).toContain("2 min ago");
    expect(live).toContain(new Date(since).toLocaleString());
    const stale = render({ app: scaled, now: now + 60_000, halted: { at: now, why: "connection lost" } });
    expect(stale).toContain("2 min ago");
  });
  it("a stale map has no action buttons", () => {
    const html = render({ halted: { at: 1, why: "connection lost" } });
    expect(html).toContain("Was running");
    expect(html).not.toMatch(/Restart|Shell|Open in browser|av-d-acts/);
  });
  it("remembers and forgets only when the group permits it", () => {
    expect(render()).not.toContain("Forget project");
    const remembered = { ...app, groups: [{ ...app.groups[0]!, canForget: true }], nodes: [{ ...db, actions: [] }], edges: [] };
    expect(render({ app: remembered, selection: { type: "node", id: "db" } })).toContain("Forget project");
  });
  it("explains what a Compose dependency means without inferring live traffic", () => {
    const html = render({ selection: { type: "edge", id: "dependency" } });
    expect(html).toContain("Declared in Compose");
    expect(html).toContain("depends on");
    expect(html).toContain("compose.yaml");
    expect(html).not.toMatch(/trace|telemetry|calls/i);
  });
  it("shows missing data, log errors and skipped lines separately", () => {
    const whole = { selection: undefined };
    expect(render(whole)).toContain("No logs yet");
    expect(render({ ...whole, loadingLogs: true })).toContain("Loading logs");
    const html = render({ ...whole, logError: "Log driver unavailable", retryLogs: noop, droppedLogs: 4 });
    expect(html).toContain("Log driver unavailable");
    expect(html).toContain("Try again");
    expect(html).toContain("4 lines");
    expect(html).not.toMatch(/No logs yet|trace|telemetry/i);
    expect(render({ ...whole, app: { ...app, nodes: [db] } })).toContain("No logs available");
  });
  it("shows the most recent error for a failing container without another node's lines", () => {
    const error = (node: string, text: string) => ({ node, level: "error" as const, text, time: 123 });
    const html = render({
      app: { ...app, nodes: [{ ...api, status: "failing" }, db] },
      logs: [error("api", "first failure"), { ...error("api", "latest failure"), previous: true }, error("db", "other issue")],
    });
    expect(html).toContain("latest failure");
    expect(html).toContain("Previous run");
    expect(html).not.toMatch(/first failure|other issue/);
  });
  it("labels a log containing only the terminated run once, above the lines", () => {
    const first = { node: "api", level: "error" as const, text: "OOM", time: 123, previous: true };
    const next = { ...first, text: "\tat example", time: 124 };
    const log = render({ selection: undefined, logs: [first, next] });
    expect(log.match(/class="av-d-previous"/g)).toHaveLength(1);
    expect(log.indexOf("Previous run")).toBeLessThan(log.indexOf("Log lines"));
    const mixed = render({ selection: undefined, logs: [first, { ...next, previous: false }] });
    expect(mixed.split("Log lines")[0]).not.toContain("Previous run");
  });
});

const receiving: Sources = { engine: "own", helper: "ready", telemetry: "receiving" };
const trace: Trace = {
  id: "cd".repeat(16), name: "POST /checkout", duration: 23, time: 123, error: true,
  spans: [
    { id: "a", node: "api", name: "checkout", start: 0, duration: 23, error: "500", kind: "server", attributes: {} },
    { id: "b", node: "api", parent: "a", peer: "db", name: "UPDATE orders", start: 1, duration: 21, error: "lock timeout", kind: "client", attributes: {} },
  ],
};

describe("Trace details", () => {
  const selection = { type: "trace" as const, id: trace.id };
  const logs = [{ node: "api", text: "conflict", level: "error" as const, time: 131, traceId: trace.id }];
  const all = { selection: undefined, whole: "traces" as const };
  it("shows the route and failure in the list and the actual failing step in the waterfall", () => {
    const list = render({ ...all, traces: [trace] });
    expect(list).toContain("POST /checkout");
    expect(list).toContain("db: lock timeout");
    expect(list).toContain("api → db");
    expect(list).toContain("Slowest");
    const html = render({ selection, traces: [trace], logs, onHighlight: noop });
    expect(html).toContain("Failed in api, in its call to db: lock timeout");
    expect(html).toContain("Show it");
    expect(html).toContain("Steps of this trace");
    expect(html).toContain("UPDATE orders");
    expect(html).toContain("av-d-bar is-passed");
    expect(html).toContain("av-d-bar is-failed");
    expect(html).toContain("The map shows the way of this trace");
    expect(html).toContain('class="av-d-count">1');
  });
  it("links only lines that name a trace and avoids an incomplete waterfall", () => {
    const html = render({ selection: undefined, logs: [...logs, { ...logs[0]!, traceId: undefined }] });
    expect(html.match(/class="av-d-line-trace"/g)).toHaveLength(1);
    expect(render({ selection })).toContain("This trace is no longer kept");
    expect(render({ selection, traces: [{ ...trace, moreSpans: true }] })).not.toContain("Steps of this trace");
  });
  it("names a retained external destination after its live edge has expired", () => {
    const destination = (peer: string) => ({ ...trace, spans: [trace.spans[0]!, { ...trace.spans[1]!, peer }] });
    const traces = [destination("external/customers.test")];
    const sources: Sources = { ...receiving, telemetry: "off", hasTraces: true };
    expect(render({ ...all, traces, sources })).toContain("api → customers.test");
    expect(render({ selection, traces, sources })).toContain("in its call to customers.test");
    const address = "user:secret@customers.test/path?token=abc";
    expect(render({ selection, traces: [destination("external/" + address)], sources })).toContain("in its call to " + address);
    expect(render({ selection, traces: [destination("removed/old")], sources })).toContain("in its call to Removed");
  });
  it("distinguishes receiving without traces, listening, encrypted, missing and off", () => {
    const empty = (sources: Partial<Sources>) => render({ ...all, sources: { ...receiving, ...sources }, actions: { collectTelemetry: noop } });
    expect(empty({})).toContain("No traces yet");
    expect(empty({ telemetry: "none-seen", standIn: "otel:4317" })).toContain("listening at otel:4317");
    expect(empty({ telemetry: "encrypted" })).toContain("No traces to read");
    expect(empty({ telemetry: "encrypted" })).not.toContain("unencrypted");
    expect(empty({ telemetry: "nothing-listening" })).toContain("nothing listens");
    expect(empty({ telemetry: "nothing-listening", unservedTarget: "missing:4317" })).toContain("missing:4317");
    expect(empty({ telemetry: "none-seen" })).toContain("None have arrived");
    for (const engine of ["none", "denied", "shared"] as const) {
      const html = empty({ engine, telemetry: "none-seen", telemetryDetail: "Capture needs a private engine." });
      expect(html).toContain("Capture needs a private engine.");
      expect(html).not.toContain("began listening");
    }
    expect(empty({ telemetry: "off" })).toContain("Turn on telemetry");
    expect(empty({ telemetry: "off" })).not.toContain("Collect telemetry");
    const off = { ...receiving, telemetry: "off" as const };
    expect(render({ selection, sources: off })).toContain("Telemetry is off");
    expect(render({ ...all, sources: off, traces: [trace] })).toContain("POST /checkout");
  });
});

describe("Call measurements and connection details", () => {
  const measured: AppEdge = { ...app.edges[0]!, source: "traces", rps: 1.5, errors: 0.1, p50: 8, p95: 21 };
  const socket: AppEdge = { ...app.edges[0]!, source: "sockets" };
  const withEdges = (...edges: AppEdge[]): App => ({ ...app, nodes: [api, { ...db, status: "running" }], edges });
  const line = { selection: { type: "edge" as const, id: measured.id } };
  const database = { selection: { type: "node" as const, id: db.id } };

  it("shows measured rates and latency on both services and recent calls on the line", () => {
    const active = { sources: receiving, app: withEdges(measured), traces: [trace] };
    const from = render(active), to = render({ ...database, ...active }), edge = render({ ...line, ...active });
    expect(from).toContain("Calls");
    expect(to).toContain("Called by");
    expect(to).toContain("Calls to it");
    for (const html of [from, to, edge]) {
      expect(html).toContain("1.5/s");
      expect(html).toContain("10%");
    }
    for (const html of [from, to]) expect(html).toContain('class="av-d-p50">8.0 ms</span><span>21 ms</span>');
    expect(edge).toContain("<dt>Typical (p50)</dt><dd>8.0 ms</dd>");
    expect(edge).toContain("<dt>Slow (p95)</dt><dd>21 ms</dd>");
    expect(edge).toContain("How long each call took");
    expect(edge).toContain("Recent calls");
    expect(edge).toContain("lock timeout");
    expect(edge).toContain("1 failed");
  });

  it("does not fill in missing measurements or hide a measured zero", () => {
    const partial = withEdges({ ...measured, errors: undefined, p50: undefined, p95: undefined });
    expect(render({ ...database, app: partial })).not.toContain("0%");
    const html = render({ ...line, app: partial });
    expect(html.match(/not known/g)).toHaveLength(3);
    expect(html).not.toMatch(/0%|0 ms/);
    expect(html).toContain("none of their traces is kept");
    expect(render({ ...line, app: partial, traces: [{ ...trace, spans: [trace.spans[0]!] }] })).toContain("no matching steps");
    const empty = render({ ...line, app: withEdges({ ...measured, errors: 0, rps: 0 }) });
    expect(empty).toContain("0%");
    expect(empty).toContain(">0/s<");
  });

  it("distinguishes open and past connections without claiming a rate, duration or failure share", () => {
    const open = withEdges({ ...socket, rps: 0, errors: 0, p95: 0 });
    expect(render({ ...database, app: open })).toContain("open, call rate unknown");
    const html = render({ ...line, app: open, sources: { ...receiving, telemetry: "off" }, actions: { collectTelemetry: noop } });
    expect(html).toContain("Open connection, call rate unknown");
    expect(html).toContain("Turn on telemetry");
    expect(html).not.toMatch(/0%|0 ms|>0\/s<|Recent calls/);
    expect(render({ ...line, app: { ...app, edges: [socket] } })).toContain("Was connected");
  });

  it("describes a sender's collector separately from application callers", () => {
    const active: App = {
      ...app, nodes: [{ ...api, telemetry: true }, { ...db, kind: "collector", name: "otel", status: "running" }],
      edges: [{ ...socket, plumbing: true }],
    };
    const sender = render({ app: active, sources: receiving });
    expect(sender).toContain("sent to");
    expect(sender).toContain("otel");
    expect(sender).not.toContain("open, call rate unknown");
    expect(render({ ...line, app: active, sources: receiving })).toContain("it carries telemetry");
  });

  it("keeps showing calls to a stopped service and gives no health claim for external services", () => {
    expect(render({ ...database, app: { ...app, edges: [measured] } })).toContain("Calls to it");
    const external = render({ ...database, app: { ...app, nodes: [api, { ...db, kind: "external", status: "running", actions: [] }] } });
    expect(external).toContain("Outside this instance");
    expect(external).not.toContain("Running");
  });
});

describe("Trace history", () => {
  const result = { traces: [], lines: [], loading: false, fetching: false, retry: noop };
  const selection = { type: "trace" as const, id: trace.id };
  afterEach(() => vi.restoreAllMocks());

  it("asks the daemon for a service's filtered list and sends no query for the overview", () => {
    const from = { selection: { type: "node" as const, id: "db" } };
    expect(traceQuery({ ...from, tab: "traces" }, { query: "  orders  ", show: "errors" }))
      .toEqual({ nodes: ["db"], errorsOnly: true, slowest: false, text: "orders" });
    expect(traceQuery({ selection: undefined, tab: "traces" }, { query: "", show: "slowest" }))
      .toEqual({ nodes: undefined, errorsOnly: false, slowest: true, text: undefined });
    expect(traceQuery({ ...from, tab: "overview" }, { query: "", show: "newest" })).toBeUndefined();
    expect(traceQuery(undefined, { query: "", show: "newest" }, { ...app.edges[0]!, source: "traces" })).toEqual({ kind: "calls", nodes: ["db"] });
  });

  it("offers another page, retry and loading without replacing the filter", () => {
    const list = { selection: undefined, whole: "traces" as const, sources: receiving };
    const query = vi.spyOn(history, "useHistory").mockImplementation((q) => q ? { ...result, loading: true } : result);
    const waiting = render(list);
    expect(waiting).toContain("Loading traces");
    expect(waiting).toContain("Filter by name or id");
    expect(waiting).not.toContain("No traces yet");
    query.mockImplementation((q) => q ? { ...result, error: "Could not query" } : result);
    const error = render(list);
    expect(error).toContain("Could not query");
    expect(error).toContain("Try again");
    expect(render({ selection })).toContain("Could not load the trace");
    query.mockImplementation((q) => q ? { ...result, traces: [trace], more: noop } : result);
    const page = render(list);
    expect(page).toContain("Load more");
    expect(page).toContain("1 trace shown");
    query.mockImplementation((q) => q ? { ...result, traces: [trace], more: noop, counts: { total: 41, failed: 12, matching: 8 } } : result);
    const filtered = render(list);
    expect(filtered).toContain("8 of 41 traces");
    expect(filtered).toContain('class="av-d-count">12');
    expect(filtered).toContain("Load more");
  });

  it("counts only this trace's logs and combines stored and live copies once", () => {
    const line = { node: "api", text: "conflict", level: "error" as const, time: 131, traceId: trace.id };
    const unrelated = { ...line, traceId: "other" };
    const query = vi.spyOn(history, "useHistory").mockImplementation((q) =>
      !q ? result : q.kind === "logs" ? { ...result, lines: [line, unrelated] } : { ...result, traces: [trace] });
    const html = render({ selection, logs: [line, unrelated], sources: receiving });
    expect(query).toHaveBeenCalledWith({ traceId: trace.id });
    expect(query).toHaveBeenCalledWith({ kind: "logs", traceId: trace.id });
    expect(html).toContain("UPDATE orders");
    expect(html).toContain('class="av-d-count">1');
    query.mockImplementation((q) => q ? { ...result, loading: true } : result);
    expect(render({ selection, sources: receiving })).toContain("Loading trace");
  });
});

describe("Trace context", () => {
  const picked = "b";
  const request = {
    ...trace, spans: [trace.spans[0]!, { ...trace.spans[1]!, attributes: { "db.operation": "UPDATE", password: "qa-password", "url.full": "http://user:qa-pass@db/?token=ABC", "db.statement": "SELECT 'qa-password'" } }],
  };
  const line = { node: "api", time: 134, level: "error" as const, traceId: trace.id, text: "lock conflict" };
  const lines = [line, { ...line, text: "other request", traceId: "other" }, { ...line, text: "after commit", time: 301 }];
  function context(tab: TraceTab, logs: Data["logs"]) {
    const value: Data = {
      app, logs, now: 302, actions: {}, busy: {},
      nodes: new Map(app.nodes.map((n) => [n.id, n])), edges: new Map(),
      name: (id) => id, hue: () => "gray", go: noop, highlight: noop, places: { logs: new Map(), rows: new Map() },
    };
    return renderToStaticMarkup(createElement(DetailProvider, { value },
      createElement(TraceView, { trace: request, tab, onMap: true, picked, asked: 1, onPick: noop })));
  }
  it("shows only this step's logs and offers a copy button for every attribute", () => {
    const html = context("time", lines);
    expect(html).toContain("lock conflict");
    expect(html).not.toMatch(/other request|after commit/);
    expect(html).toContain("Copy db.operation");
    expect(html).toContain("lock timeout");
    expect(html).toContain("qa-password");
    expect(html).toContain("http://user:qa-pass@db/?token=ABC");
    expect(html).toContain("SELECT &#x27;qa-password&#x27;");
    for (const key of ["password", "url.full", "db.statement"]) expect(html).toContain("Copy " + key);
  });
  it("groups all logs naming the trace and explains a missing correlation", () => {
    const html = context("logs", lines);
    expect(html).toContain("lock conflict");
    expect(html).toContain("after commit");
    expect(html).not.toMatch(/other request|av-d-line-trace|av-d-follow/);
    expect(context("logs", [])).toContain("No line names this trace");
  });
});
