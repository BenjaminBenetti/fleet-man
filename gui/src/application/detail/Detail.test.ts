import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterAll, describe, expect, it, vi } from "vitest";
import type { App, AppNode, Sources, Trace } from "../model";
import { Detail, type DetailProps } from "./Detail";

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
function render(overrides: Partial<DetailProps> = {}) {
  const props: DetailProps = {
    app, logs: [], selection: { type: "node", id: api.id }, onSelect: noop, onClose: noop,
    actions: {
      can(id, action, port) {
        const node = props.app.nodes.find((n) => n.id === id);
        return !!(action === "openPort" && port ? node?.published?.includes(port) : node?.actions?.includes(action));
      },
      start: noop, stop: noop, restart: noop, shell: noop, openPort: noop, forget: noop,
    },
    ...overrides,
  };
  return renderToStaticMarkup(createElement(Detail, props));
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
  it("distinguishes receiving without traces, listening, encrypted, missing and off", () => {
    const empty = (sources: Partial<Sources>) => render({ ...all, sources: { ...receiving, ...sources }, actions: { collectTelemetry: noop } });
    expect(empty({})).toContain("No traces yet");
    expect(empty({ telemetry: "none-seen", standIn: "otel:4317" })).toContain("listening at otel:4317");
    expect(empty({ telemetry: "encrypted" })).toContain("No traces to read");
    expect(empty({ telemetry: "nothing-listening" })).toContain("nothing listens");
    expect(empty({ telemetry: "none-seen" })).toContain("None have arrived");
    expect(empty({ telemetry: "off" })).toContain("Turn on telemetry");
    expect(empty({ telemetry: "off" })).not.toContain("Collect telemetry");
  });
});
