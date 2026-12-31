import { describe, expect, it } from "vitest";
import { APP } from "../../../test/application/shop";
import type { App, AppNode } from "../model";
import { breakdown, causeOf, count, countOf, describe as description, gist, isFailing, isPast, lasting, list, ms, noteOf, rate, share, short, tick, troubles, whatIs, worst } from "./words";

const node = (id: string) => APP.nodes.find((n) => n.id === id)!;

describe("numbers", () => {
  it("shows times with the digits that matter", () => expect([0.02, 0.6, 9.96, 163.4, 1240, 12_340, 124_000].map(ms)).toEqual(["< 0.1 ms", "0.6 ms", "10 ms", "163 ms", "1.24 s", "12.3 s", "2 min 4 s"]));
  it("shows ticks short", () => expect([0, 50, 2500].map(tick)).toEqual(["0", "50 ms", "2.5 s"]));
  it("shows slow rates by the minute", () => expect([0, 0.05, 2.6, 48].map(rate)).toEqual(["0/s", "3/min", "2.6/s", "48/s"]));
  it("never rounds a failure away", () => expect([0, 0.0002, 0.004, 0.13].map(share)).toEqual(["0%", "< 0.1%", "0.4%", "13%"]));
  it("says how long", () => expect([5e3, 36e4, 3 * 36e5, 72 * 36e5].map((t) => lasting(0, t))).toEqual(["5 s", "6 min", "3 h", "3 days"]));
  it("counts and lists", () => expect([count(1, "line"), count(1200, "line"), list(["a", "b", "c"]), list(["a"])]).toEqual(["1 line", "1,200 lines", "a, b and c", "a"]));
});

describe("whatIs", () => {
  it("names the product or the language", () => expect(["storefront/postgres", "payments/payments-api", "customers-db", "instance/admin"].map((id) => whatIs(node(id)))).toEqual(["PostgreSQL 16 database", "Go service", "PostgreSQL database", "Node.js process"]));
  it("does not guess", () => expect(whatIs({ id: "x", name: "x", kind: "unknown", status: "running" })).toBe("Not recognised"));
  it("does not use another product's tag after correcting the type", () => {
    const cache = { ...node("storefront/redis"), image: "example/node:22-alpine" };
    expect(whatIs(cache)).toBe("Redis cache");
    expect(whatIs({ ...cache, image: "example/redis:7-alpine" })).toBe("Redis 7 cache");
  });
  it("does not say telemetry twice", () => expect(whatIs(node("platform/otel-collector"))).toBe("OpenTelemetry 0.121 collector"));
});

describe("counting", () => {
  it("names every state, and all of them add up", () => {
    expect(countOf(APP.nodes)).toBe("1 failing, 1 unhealthy, 1 starting, 1 stopped, 1 not created, 1 finished, 17 running");
    expect(countOf([node("storefront/web")])).toBe("1 running");
  });
  it("is broken down with names", () => expect(breakdown(APP.nodes).slice(0, 4)).toEqual(["1 failing: indexer", "1 unhealthy: api", "1 starting: opensearch", "1 stopped: email-worker"]));
  it("is short for a collapsed group", () => {
    const of = (g: string) => gist(APP.nodes.filter((n) => n.group === g));
    expect([of("search"), of("storefront"), of("payments"), of("platform")]).toEqual(["1 failing of 3", "1 unhealthy of 10", "3 of 4 running", "5 running"]);
  });
  it("cuts a long list", () => expect(short(["a", "b", "c", "d", "e", "f"])).toBe("a, b, c, d and 2 more"));
  it("does not call a group well when some of it is stopped", () => expect([worst(["running", "stopped"]), worst(["running", "completed"]), worst(["stopped", "stopped"]), worst(["running", "stopped", "unhealthy"])]).toEqual(["partly", "running", "stopped", "unhealthy"]));
});

describe("what wants a look", () => {
  const app = (change: Partial<App>): App => ({ ...APP, ...change }), stopped = (id: string, more: Partial<AppNode> = {}) => APP.nodes.map((n): AppNode => (n.id === id ? { ...n, status: "stopped", ...more } : n));
  it("is what fails, before what is unhealthy", () => expect([...troubles(APP)]).toEqual([["search/indexer", "failing"], ["storefront/api", "unhealthy"]]));
  it("is also one that is stopped but still called", () => expect([...troubles(app({ nodes: stopped("storefront/orders") }))].at(-1)).toEqual(["storefront/orders", "called"]));
  it("does not count telemetry exports or self calls as a live caller", () => {
    const to = "storefront/orders";
    const edge = { id: "export", source: "traces" as const, from: "storefront/api", to, rps: 12 };
    expect(troubles(app({ nodes: stopped(to), edges: [{ ...edge, plumbing: true }, { ...edge, id: "own", from: to }] })).has(to)).toBe(false);
  });
  it("and one that ended with an error", () => {
    expect([...troubles(app({ nodes: stopped("platform/minio", { exitCode: 137 }) }))].at(-1)).toEqual(["platform/minio", "ended"]);
    expect(troubles(app({ nodes: stopped("platform/minio", { exitCode: 0 }) })).size).toBe(2);
  });
});

describe("causes", () => {
  const cause = (reason: string | undefined, more: Partial<AppNode> = {}) => causeOf({ id: "x", name: "x", kind: "service", status: "failing", reason, ...more }, "failing");
  it.each([
    [node("search/indexer").reason, "Out of memory"], [node("storefront/api").reason, "Health check 503"], ["crash loop: exit code 1, 8 restarts", "Exit code 1"], ["readiness probe failing: timeout after 1 s", "Probe timed out"],
    ['readiness probe failing: Get "http://10.244.1.17:8080/readyz": context deadline exceeded', "Probe timed out"], ["image pull failed: manifest unknown", "Image not found"], ["no space left", "no space left"], ["password=AbC", "password=AbC"], ["something nobody has thought of before happened", "Failing"], [undefined, "Failing"],
  ])("%s is %s", (reason, words) => { expect(cause(reason)).toBe(words); expect(words.split(" ").length).toBeLessThanOrEqual(3); });
  it("takes the daemon's word first", () => expect(cause("x", { cause: "Disk full" })).toBe("Disk full"));
});

describe("notes and lines", () => {
  it("keeps the warning about incoming calls beside an earlier stop reason", () => {
    const n = { ...node("storefront/email-worker"), cause: "Exit 0", reason: "Exited with code 0" };
    expect(noteOf(n, "called")).toEqual({ text: "Stopped, still called", full: `Stopped, still called. ${n.reason}` });
  });
  it("distinguishes socket evidence from observed calls in the accessible name", () => {
    const n = node("storefront/web");
    const label = description(n, { ...APP, edges: [{ id: "c", from: n.id, to: "storefront/api", source: "sockets" }] });
    expect(label).toContain("Connection seen with api, call rate unknown");
    expect(label).not.toContain("Calls api");
  });
  it("shows a published port on the map even when internal ports come first", () => {
    const web = { ...node("storefront/web"), ports: [80, 8080], published: [8080] };
    expect(noteOf(web)).toEqual({ text: "Node.js · :8080", port: ":8080" });
    expect(whatIs({ ...node("platform/otel-collector"), product: "otel-collector" })).toBe("OpenTelemetry 0.121 collector");
  });
  it("says what is wrong before what it is", () => {
    expect(noteOf(node("storefront/api"), "unhealthy")).toEqual({ text: "Health check 503", full: node("storefront/api").reason });
    expect(noteOf(node("storefront/web"))).toEqual({ text: "Node.js · :3000", port: ":3000" });
    expect(noteOf(node("storefront/email-worker")).text).toBe("Stopped");
  });
  it("calls a line failing from one in a hundred on, and only when traces say so", () => expect([{ errors: 0.004 }, { errors: 0.01 }].map((l) => isFailing({ ...l, source: "traces" })).concat(isFailing({ errors: 1, source: "sockets" }))).toEqual([false, true, false]));
  it("does not claim an open connection to what does not run", () => {
    const nodes = new Map(APP.nodes.map((n) => [n.id, n])), e = APP.edges.find((x) => x.id === "platform/keycloak>storefront/postgres")!;
    expect(isPast(e, nodes)).toBe(false);
    expect(isPast(e, new Map(nodes).set(e.from, { ...nodes.get(e.from)!, status: "stopped" }))).toBe(true);
  });
});
