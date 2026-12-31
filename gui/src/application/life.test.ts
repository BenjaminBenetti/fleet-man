import { describe, expect, it } from "vitest";
import { stateOf } from "./shared/words";
import { arrive, begin, collect, cutShort, restart, setKind, start, step, stop, stopCollecting, traffic, type Life } from "../../test/application/life";
import { general, scenario, SCENARIOS } from "../../test/application/scenarios";
import { APP, SOURCES, TRACES } from "../../test/application/shop";

const run = (l: Life, ticks: number, noise = true) => { for (let i = 0; i < ticks; i++) l = step(l, noise); return l; };
const shop = () => begin(scenario("storefront/checkout-fix").start);
const state = (l: Life, id: string) => stateOf(l.app.nodes.find((n) => n.id === id)!);
const edge = (l: Life, id: string) => l.app.edges.find((e) => e.id === id)!;

describe("a made-up instance", () => {
  it("is the same on every run", () => expect(JSON.stringify(run(shop(), 100))).toBe(JSON.stringify(run(shop(), 100))));
  it.each(SCENARIOS.map((s) => [s.title, s] as const))("%s: goes on for three minutes, with lines and traces in order and of things that are there", (_, s) => {
    const l = run(begin(s.start), 180), ids = new Set(l.app.nodes.map((n) => n.id));
    expect(l.logs.every((x, i) => ids.has(x.node) && (!i || l.logs[i - 1]!.time <= x.time))).toBe(true);
    expect(l.logs.at(-1)?.time ?? 0).toBeLessThanOrEqual(l.now);
    expect(l.traces.every((t, i) => (!i || l.traces[i - 1]!.time >= t.time) && t.spans.length > 0)).toBe(true);
    expect(l.app.edges.every((e) => e.source === "traces" || e.rps === undefined)).toBe(true);
  });
  it("moves its numbers a little", () => {
    const all = Array.from({ length: 60 }, (_, i) => traffic(APP, i * 2).edges.find((e) => e.id === "storefront/gateway>storefront/api")!.rps!);
    expect(Math.min(...all)).toBeGreaterThan(11);
    expect(Math.max(...all)).toBeLessThan(17);
    expect(new Set(all).size).toBeGreaterThan(3);
  });
  it("has one that fails, tries again and fails again", () => {
    const seen: string[] = [];
    let l = shop();
    for (let i = 0; i < 60; i++) { l = step(l); const s = state(l, "search/indexer"); if (seen.at(-1) !== s) seen.push(s); }
    expect(seen).toEqual(["failing", "starting", "failing"]);
    expect(l.app.nodes.find((n) => n.id === "search/indexer")!.restarts).toBe(13);
  });
  it("stands still without noise, but does what it is told", () => {
    const l = run(shop(), 30, false);
    expect([l.app, l.logs, l.traces]).toEqual([shop().app, shop().logs, shop().traces]);
    expect(state(run(stop("storefront/web")(l), 3, false), "storefront/web")).toBe("stopped");
  });
});

describe("stop, start and restart", () => {
  it("stops one: it calls nothing, and calls to it fail", () => {
    let l = stop("storefront/orders")(run(shop(), 4));
    expect(l.busy).toEqual({ "storefront/orders": "Stopping" });
    l = run(l, 4);
    expect([l.busy, state(l, "storefront/orders")]).toEqual([{}, "stopped"]);
    expect(edge(l, "storefront/api>storefront/orders")).toMatchObject({ errors: 1 });
    expect(edge(l, "storefront/api>storefront/orders").rps).toBeGreaterThan(0);
    expect(edge(l, "storefront/orders>payments/payments-api").rps).toBe(0);
    expect(edge(l, "payments/fraud-check>customers-db").rps).toBe(0);
    l = run(l, 60);
    const cut = l.traces.filter((t) => t.time > l.now - 60_000 && t.name === "POST /checkout");
    expect(cut.length).toBeGreaterThan(0);
    expect(cut.every((t) => t.error && t.spans.every((s) => s.node !== "storefront/orders"))).toBe(true);
    l = run(start("storefront/orders")(l), 8);
    expect(state(l, "storefront/orders")).toBe("running");
    expect(edge(l, "storefront/orders>payments/payments-api").rps).toBeGreaterThan(1);
  });
  it("restarts one that is unhealthy: well for a while, and then not", () => {
    let l = run(restart("storefront/api")(shop()), 1);
    expect([l.busy, state(l, "storefront/api")]).toEqual([{ "storefront/api": "Restarting" }, "starting"]);
    l = run(l, 4);
    expect([l.busy, state(l, "storefront/api")]).toEqual([{}, "running"]);
    expect(state(run(l, 15), "storefront/api")).toBe("unhealthy");
  });
  it("runs a job again, and it finishes", () => {
    const l = run(start("storefront/migrate")(shop()), 4);
    expect(state(l, "storefront/migrate")).toBe("running");
    expect(state(run(l, 6), "storefront/migrate")).toBe("completed");
  });
  it("sees the connections of one that was never there before", () => expect(edge(run(start("storefront/email-worker")(shop()), 10), "storefront/email-worker>storefront/rabbitmq").source).toBe("sockets"));
  it("does one thing at a time", () => expect(run(stop("storefront/web")(restart("storefront/web")(shop())), 8).app.nodes.find((n) => n.id === "storefront/web")!.status).toBe("running"));
});

describe("a request on a way that is cut", () => {
  const up = (...down: string[]) => (id: string) => !down.includes(id), name = (id: string) => id.split("/").pop()!, checkout = TRACES.find((t) => t.name === "POST /checkout" && !t.error)!;
  it("is as it was when all is well", () => expect(cutShort(checkout, up(), name)).toEqual({ trace: checkout }));
  it("does not come when the first is down", () => expect(cutShort(checkout, up("storefront/gateway"), name)).toBeUndefined());
  it("fails where it stops, all the way back", () => {
    const { trace, why } = cutShort(checkout, up("storefront/orders"), name)!;
    expect(trace.error).toBe(true);
    expect(trace.spans.filter((s) => s.error).map((s) => [s.node, s.error])).toEqual([["storefront/gateway", "api failed"], ["storefront/api", "connect ECONNREFUSED orders"], ["storefront/api", "connect ECONNREFUSED orders"]]);
    expect(why).toMatchObject({ node: "storefront/api" });
  });
  it("only leaves out the worker that is down: its message waits", () => {
    const { trace } = cutShort(checkout, up("storefront/order-worker"), name)!;
    expect(trace.error).toBe(false);
    expect(trace.spans.some((s) => s.node === "storefront/order-worker")).toBe(false);
  });
});

describe("the ways out of an empty panel", () => {
  it("collects telemetry without being asked: first it waits, then lines get their numbers one trace after another", () => {
    let l = begin(scenario("storefront/new-cart").start);
    const traced = (x: Life) => x.app.edges.filter((e) => e.source === "traces").length;
    expect([l.waiting, traced(l)]).toEqual([true, 0]);
    l = run(l, 9);
    expect([l.waiting, l.sources.telemetry]).toEqual([false, "receiving"]);
    const first = traced(l);
    expect(first).toBeGreaterThan(0);
    l = run(l, 60);
    expect(traced(l)).toBeGreaterThan(first);
    expect(l.app.nodes.filter((n) => n.telemetry).length).toBeGreaterThan(5);
    expect(l.sources.standIn).toBe("otel-collector:4317");
  });
  it("keeps no number of a line once telemetry is turned off, and finds them again when it is on", () => {
    for (const key of ["storefront/new-cart", "storefront/checkout-fix"]) {
      let l = run(stopCollecting(run(begin(scenario(key).start), 30)), 20);
      expect(l.sources).toMatchObject({ telemetry: "off", standIn: undefined });
      expect(l.app.edges.filter((e) => e.source === "traces" || e.rps !== undefined || e.p95 !== undefined)).toEqual([]);
      const had = l.traces.length;
      expect(run(l, 20).traces.length).toBe(had);
      l = run(collect(l), 60);
      expect(l.app.edges.filter((e) => e.source === "traces").length).toBeGreaterThan(3);
    }
  });
  it("starts a stopped instance and what runs in it", () => {
    let l = general("storefront/search-tuning").startInstance(begin(scenario("storefront/search-tuning").start));
    expect(l.situation).toMatchObject({ state: "instance-starting" });
    l = run(l, 40);
    expect(l.situation).toBeUndefined();
    expect(l.app.nodes.filter((n) => stateOf(n) === "running").length).toBeGreaterThan(14);
  });
  it("starts a compose file: only its containers come", () => {
    const l = run(general("storefront/docs-update").startFile("payments/compose.yaml")(begin(scenario("storefront/docs-update").start)), 12);
    expect(l.app.nodes.map((n) => [n.name, stateOf(n)])).toEqual([["payments-api", "running"], ["fraud-check", "running"], ["ledger-db", "running"], ["webhook-relay", "absent"]]);
  });
  it("starts the cluster: its namespace comes, the rest stays", () => {
    let l = general("").startCluster(begin(scenario("storefront/cluster-off").start));
    expect(l.trying).toBe(true);
    l = run(l, 5);
    expect([l.trying, l.sources.clusters?.[0]?.state, state(l, "storefront/web")]).toEqual([false, "on", "running"]);
    expect(state(run(l, 14), "search/search-api")).toBe("running");
  });
  it("takes the user's word on what something is, and gives it back", () => {
    let l = setKind("storefront/web", "cache", "redis")(shop());
    expect(l.app.nodes.find((n) => n.id === "storefront/web")).toMatchObject({ kind: "cache", product: "redis" });
    expect(l.corrected!.has("storefront/web")).toBe(true);
    l = setKind("storefront/web")(l);
    expect(l.app.nodes.find((n) => n.id === "storefront/web")).toMatchObject({ kind: "web", runtime: "node" });
  });
  it("lets everything of an application arrive", () => expect(run(arrive(APP)(begin({ sources: SOURCES })), 30).app.nodes.filter((n) => n.status === "absent").length).toBe(1));
});
