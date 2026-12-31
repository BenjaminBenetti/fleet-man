import { describe, expect, it } from "vitest";
import type { Span, Trace } from "../../model";
import { APP, TRACES } from "../../../../test/application/shop";
import { callsOn, cameIn, origin, rowOf, seat, selfTime, spanTree, timeSpent, touched, tracePath, waterfallRows, wayTo } from "./spans";

const span = (id: string, parent: string | undefined, node: string, start: number, duration: number, more: Partial<Span> = {}): Span => ({ id, parent, node, name: `${node} work`, kind: "server", start, duration, attributes: {}, ...more });
const trace = (spans: Span[]): Trace => ({ id: "t", name: "t", time: 1000, duration: 100, error: false, spans });
const checkout = TRACES.find((t) => t.name === "POST /checkout" && !t.error)!;
const products = TRACES.find((t) => t.name === "GET /products")!;
const locked = TRACES.find((t) => t.spans.some((s) => s.error?.includes("lock timeout")))!;
const edge = (id: string) => APP.edges.find((e) => e.id === id)!;

describe("spanTree", () => {
  it("puts spans under their callers, by their start", () => {
    const [root] = spanTree([span("c", "a", "z", 5, 1), span("b", "a", "y", 2, 1), span("a", undefined, "x", 0, 10)]);
    expect(root!.span.id).toBe("a");
    expect(root!.children.map((n) => n.span.id)).toEqual(["b", "c"]);
    expect(root!.orphan).toBeUndefined();
  });
  it("keeps spans whose caller is missing", () => {
    const roots = spanTree([span("a", undefined, "x", 0, 10), span("b", "gone", "y", 2, 1)]);
    expect(roots.map((n) => [n.span.id, !!n.orphan])).toEqual([["a", false], ["b", true]]);
  });
  it("ends on spans that call each other, and on a span that calls itself", () => {
    const flat = (n: ReturnType<typeof spanTree>): string[] => n.flatMap((x) => [x.span.id, ...flat(x.children)]);
    expect(flat(spanTree([span("a", "b", "x", 0, 1), span("b", "a", "y", 0, 1)])).sort()).toEqual(["a", "b"]);
    expect(flat(spanTree([span("a", "a", "x", 0, 1)]))).toEqual(["a"]);
    expect(spanTree([])).toEqual([]);
  });
});

describe("waterfallRows", () => {
  it("folds calls that repeat into one row, and shows them when opened", () => {
    const tree = spanTree(products.spans);
    const rows = waterfallRows(tree);
    const repeat = rows.find((r) => r.type === "repeat")!;
    expect(repeat.type === "repeat" && repeat.nodes.length).toBe(40);
    expect(rows).toHaveLength(6);
    const open = waterfallRows(tree, new Set(), new Set([repeat.key]));
    expect(open).toHaveLength(46);
    expect(open[rows.indexOf(repeat) + 1]!.depth).toBe(repeat.depth + 1);
  });
  it("does not fold two, nor calls that led to something else", () => {
    const spans = [span("r", undefined, "x", 0, 50), ...["a", "b", "c"].map((id, i) => span(id, "r", "y", i * 10, 5)), span("d", "c", "z", 21, 1)];
    expect(waterfallRows(spanTree(spans)).map((r) => r.type)).toEqual(["span", "span", "span", "span", "span"]);
  });
  it("counts the time and the failures of a repeat", () => {
    const spans = [span("r", undefined, "x", 0, 50), ...["a", "b", "c"].map((id, i) => span(id, "r", "y", i * 10, 4 + i, i === 1 ? { error: "no" } : {}))];
    const repeat = waterfallRows(spanTree(spans))[1]!;
    expect(repeat).toMatchObject({ type: "repeat", start: 0, end: 26, total: 15, errors: 1 });
  });
  it("hides what is below a folded span, and finds the row of a span", () => {
    const tree = spanTree(checkout.spans);
    expect(waterfallRows(tree, new Set([checkout.spans[0]!.id]))).toHaveLength(1);
    const rows = waterfallRows(spanTree(products.spans));
    const price = products.spans.find((s) => s.name === "SELECT prices")!;
    expect(rows[rowOf(rows, price.id)]!.type).toBe("repeat");
    expect(rowOf(rows, "none")).toBe(-1);
  });
});

describe("a deep trace", () => {
  const chain = (n: number) => Array.from({ length: n }, (_, i) => span(`s${i}`, i ? `s${i - 1}` : undefined, "x", i, 2 * n - i, i === n - 1 ? { error: "no" } : {}));
  it("of 200 calls is laid out at once", () => {
    waterfallRows(spanTree(chain(200)));
    const tree = spanTree(chain(200)), start = performance.now(), rows = waterfallRows(tree);
    expect(performance.now() - start).toBeLessThan(20);
    expect(rows).toHaveLength(200);
    expect(rows.at(-1)!.depth).toBe(199);
  });
  it("of 20,000 does not end in an error", () => {
    const tree = spanTree(chain(20_000));
    expect(waterfallRows(tree)).toHaveLength(20_000);
    expect(origin(tree)!.id).toBe("s19999");
    expect(timeSpent(tree)).toHaveLength(1);
  });
});

describe("wayTo", () => {
  it("names what is folded over a call", () => {
    const tree = spanTree(products.spans), price = products.spans.find((s) => s.name === "SELECT prices")!, { callers, repeats } = wayTo(tree, price.id);
    expect(callers).toEqual([price.parent, products.spans.find((s) => s.id === price.parent)!.parent].filter(Boolean));
    expect(repeats).toHaveLength(1);
    const rows = waterfallRows(tree, new Set(), new Set(repeats));
    expect(rows[rowOf(rows, price.id)]!.type).toBe("span");
    expect(wayTo(tree, "none")).toEqual({ callers: [], repeats: [] });
  });
});

describe("requests from outside", () => {
  it("sees the requests that come from outside", () => {
    expect(cameIn("storefront/gateway", TRACES)).toBeGreaterThan(10);
    expect(cameIn("storefront/orders", TRACES)).toBe(0);
  });
});

describe("timeSpent", () => {
  it("leaves out the time a span waited for others", () => {
    const tree = spanTree([span("a", undefined, "x", 0, 100), span("b", "a", "y", 10, 30), span("c", "a", "y", 20, 40), span("d", "a", "z", 90, 50)]);
    expect(timeSpent(tree)).toEqual([{ node: "y", ms: 70 }, { node: "z", ms: 50 }, { node: "x", ms: 40 }]);
  });
  it("excludes nested spans of the same service from a single step's own time", () => {
    const tree = spanTree([span("a", undefined, "x", 0, 100), span("b", "a", "x", 10, 30), span("c", "a", "x", 20, 40)]);
    expect(selfTime(tree[0]!)).toBe(50);
  });
  it("gives a database the time its callers waited for it", () => {
    expect(seat({ ...span("a", undefined, "api", 0, 1), kind: "client", peer: "db" })).toBe("db");
    expect(timeSpent(spanTree(products.spans))[0]!.node).toBe("storefront/postgres");
    expect(timeSpent(spanTree(locked.spans))[0]!.node).toBe("payments/ledger-db");
  });
});

describe("a trace on the map", () => {
  it("goes through the queue to the worker", () => {
    const { nodes, edges } = tracePath(checkout, APP);
    expect(edges).toEqual(expect.arrayContaining(["storefront/orders>storefront/rabbitmq", "storefront/rabbitmq>storefront/order-worker", "payments/fraud-check>customers-db", "payments/payments-api>payments/ledger-db"]));
    expect(nodes).toContain("customers-db");
    expect(edges.every((id) => edge(id))).toBe(true);
  });
  it("uses a line drawn the other way round, and leaves out lines the map does not have", () => {
    const t = trace([span("a", undefined, "x", 0, 1, { kind: "producer", peer: "q" }), span("b", "a", "w", 2, 1, { kind: "consumer" })]);
    expect(tracePath(t, { groups: [], nodes: [], edges: [{ id: "w>q", from: "w", to: "q", source: "traces" }] })).toEqual({ nodes: ["x", "q", "w"], edges: ["w>q"], notes: {} });
  });
  it("tells how long the calls on each line took, and on which one it failed", () => {
    const { notes, wrong } = tracePath(locked, APP);
    expect(notes).toMatchObject({ "payments/payments-api>payments/ledger-db": "2.00 s" });
    expect(notes!["storefront/orders>storefront/postgres"]).toMatch(/^4 × · /);
    expect(wrong).toEqual({ edge: "payments/payments-api>payments/ledger-db" });
    expect(tracePath(checkout, APP).wrong).toBeUndefined();
    expect(tracePath(trace([span("a", undefined, "x", 0, 1, { error: "no" })]), { groups: [], nodes: [], edges: [] }).wrong).toEqual({ node: "x" });
  });
  it("names what it touched in order", () => {
    expect(touched(checkout).slice(0, 4)).toEqual(["storefront/gateway", "storefront/api", "storefront/redis", "storefront/orders"]);
  });
  it("visits the caller first even when the SDK reports several hops in the same millisecond", () => {
    const t = trace([
      span("1", "2", "api", 0, 5, { kind: "client", peer: "db" }),
      span("2", "3", "api", 0, 6),
      span("3", "4", "web", 0, 7, { kind: "client", peer: "api" }),
      span("4", undefined, "web", 0, 8, { caller: "gateway" }),
    ]);
    const path = ["gateway", "web", "api", "db"];
    expect(touched(t)).toEqual(path);
    expect(tracePath(t, APP).nodes).toEqual(path);
  });
  it("finds where a failure began", () => {
    expect(origin(spanTree(locked.spans))).toMatchObject({ node: "payments/payments-api", peer: "payments/ledger-db", name: "UPDATE accounts" });
    expect(origin(spanTree(checkout.spans))).toBeUndefined();
  });
});

describe("callsOn", () => {
  it("links verified callers to root and orphan steps without adding a span or an outside request", () => {
    const link = { id: "x>y", from: "x", to: "y", source: "traces" as const };
    const app = { nodes: [], groups: [], edges: [link] };
    for (const kind of ["server", "consumer"] as const) for (const parent of [undefined, "missing"]) {
      const step = span("root", parent, "y", 1, 5, { kind, caller: "x", error: "timeout" });
      const t = trace([step]);
      expect(callsOn(link, [t])).toEqual([{ trace: t, span: step, time: 1001, duration: 5, error: "timeout" }]);
      expect(touched(t)).toEqual(["x", "y"]);
      expect(cameIn("y", [t])).toBe(0);
      expect(tracePath(t, app)).toEqual({ nodes: ["x", "y"], edges: ["x>y"], notes: { "x>y": "5.0 ms" }, wrong: { edge: "x>y" } });
      expect(spanTree(t.spans)).toHaveLength(1);
    }
  });
  it("gives an observed parent precedence over a provisional caller, including a same-service parent", () => {
    const link = { id: "x>y", from: "x", to: "y", source: "traces" as const };
    for (const parent of ["y", "z"]) {
      const t = trace([span("a", undefined, parent, 0, 7), span("b", "a", "y", 1, 2, { caller: "x" })]);
      expect(callsOn(link, [t])).toEqual([]);
      expect(touched(t)).not.toContain("x");
      expect(tracePath(t, { nodes: [], groups: [], edges: [link] }).nodes).not.toContain("x");
      expect(callsOn({ ...link, from: "z" }, [t])).toHaveLength(parent === "z" ? 1 : 0);
    }
  });
  it("counts a call once, whether its caller or the called one told of it", () => {
    const checkouts = TRACES.filter((t) => t.name === "POST /checkout").length;
    expect(callsOn(edge("storefront/orders>payments/payments-api"), TRACES)).toHaveLength(checkouts);
    const both = trace([span("a", undefined, "x", 0, 9), span("b", "a", "x", 1, 5, { kind: "client", peer: "y" }), span("c", "b", "y", 2, 3)]);
    expect(callsOn({ id: "", from: "x", to: "y", source: "traces" }, [both])).toHaveLength(1);
  });
  it("keeps the client's time and the server's failure without double counting", () => {
    const both = trace([span("a", undefined, "x", 0, 9, { kind: "client", peer: "y" }), span("b", "a", "y", 1, 5, { error: "timeout" })]);
    const link = { id: "x>y", from: "x", to: "y", source: "traces" as const };
    expect(callsOn(link, [both])).toMatchObject([{ duration: 9, error: "timeout" }]);
    expect(tracePath(both, { groups: [], nodes: [], edges: [link] })).toMatchObject({ wrong: { edge: "x>y" }, notes: { "x>y": "9.0 ms" } });
  });
  it("has the newest first, with what failed", () => {
    const calls = callsOn(edge("payments/payments-api>payments/ledger-db"), TRACES);
    expect(calls[0]!.time).toBeGreaterThan(calls[1]!.time);
    expect(calls.filter((c) => c.error)).toHaveLength(2);
    expect(callsOn(edge("storefront/rabbitmq>storefront/order-worker"), TRACES).length).toBeGreaterThan(4);
  });
});
