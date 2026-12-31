import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterAll, expect, test, vi } from "vitest";
import type { App } from "../model";
import { shownLines } from "./density";
import { fails } from "./Ground";
import { Key } from "./Key";
import { List } from "./List";
import { lineOf, litBy, lookAt, pickedEdges } from "./look";
import { forMap, prepare } from "./prepare";
import { failureChip, lineNote } from "./Tags";
import { HOME, viewOf } from "./camera";
import { placeChips } from "./chips";
import { STEP, type Route } from "./routing";

// Shared GUI controls read these on import.
vi.hoisted(() => {
  vi.stubGlobal("window", {});
  vi.stubGlobal("document", {});
});
afterAll(() => vi.unstubAllGlobals());

const shop: App = {
  groups: [{ id: "shop", name: "Shop", kind: "compose" }],
  nodes: [
    { id: "web", name: "Web", status: "running", group: "shop", kind: "service", telemetry: true },
    { id: "api", name: "Api", status: "running", group: "shop", kind: "service" },
    { id: "db", name: "Orders", status: "stopped", group: "shop", kind: "database" },
    { id: "outside", name: "Partner", status: "unknown", kind: "external" },
    { id: "collector", name: "Collector", status: "running", group: "shop", kind: "collector" },
  ],
  edges: [
    { id: "request", from: "web", to: "api", source: "traces", rps: 20, errors: 0.25, p95: 83 },
    { id: "query", from: "api", to: "db", source: "traces", rps: 15, errors: 0 },
    { id: "partner", from: "api", to: "outside", source: "sockets" },
    { id: "export", from: "web", to: "collector", source: "sockets", plumbing: true },
  ],
};

test("hide collector traffic unless requested or selected, even on a folded map", () => {
  const plain = prepare(forMap(shop, false));
  expect(lineOf(plain, "export")).toBeUndefined();
  for (const model of [forMap(shop, true), forMap(shop, false, "export"), forMap(shop, false, undefined, ["export"])]) {
    const open = prepare(model);
    const pipe = lineOf(open, "export")!;
    expect(pipe.plumbing).toBe(true);
    expect(litBy(open, { item: "web" }, undefined, false)?.lines.has(pipe.id)).toBe(false);
    expect(litBy(open, { item: "web" }, undefined, true)?.lines.has(pipe.id)).toBe(true);
  }
  const toPartner = { ...shop, edges: [...shop.edges, { ...shop.edges[3]!, id: "partner-export", to: "outside" }] };
  expect(prepare(forMap(toPartner, false), new Set(["shop"])).lines[0]!.edges.map((e) => e.id)).toEqual(["partner"]);
});

test("rates and percentiles on measured lines, an explicit unknown rate on bare connections", () => {
  const scene = prepare(shop);
  const request = lineOf(scene, "request")!, partner = lineOf(scene, "partner")!;
  expect(lineNote(request)).toBe("20/s · 25% fail · p95 83 ms");
  expect(lineNote({ ...request, rps: undefined, errors: undefined, p95: undefined })).toBe("call rate unknown");
  expect(lineNote(partner)).toBe("open connection, call rate unknown");
  expect(lineNote({ ...partner, past: true })).toBe("was connected");
  expect(scene.items.find((item) => item.id === "db")?.trouble).toBe("called");
});

test("a quiet map keeps failures, reveals the selected route and marks only this request's failure", () => {
  const scene = prepare(forMap(shop, false)), request = lineOf(scene, "request")!, query = lineOf(scene, "query")!;
  expect(shownLines(scene.lines, true, {})).toEqual([request]);
  expect(shownLines(scene.lines, true, { item: "api" })).toEqual(scene.lines);
  const path = { nodes: ["web", "api", "db"], edges: ["request", "query"], notes: { request: "48 ms", query: "46 ms" }, wrong: { edge: "query" } };
  const lit = litBy(scene, undefined, path, false)!;
  expect(shownLines(scene.lines, true, {}, lit.lines)).toEqual([request, query]);
  expect(lit.way?.notes.get(query.id)).toBe("46 ms");
  expect(fails(request)).toBe(true);
  expect(fails(request, lit)).toBe(false);
  expect(fails(query, lit)).toBe(true);
  expect(lookAt(scene, { type: "trace", id: "slow" }, undefined, path, lit).must).toEqual(["api", "db"]);
  expect(lookAt(scene, { type: "trace", id: "slow" }, { item: "web" }, path, lit).must).toEqual(["web"]);
});

test("a filtered row still counts all its measured callers, except telemetry", () => {
  const scene = prepare({
    ...shop,
    edges: [
      ...shop.edges,
      { id: "other", from: "outside", to: "api", source: "traces", rps: 30, errors: 0 },
      { id: "send", from: "db", to: "api", source: "traces", rps: 75, errors: 1, plumbing: true },
    ],
  });
  const list = (id?: string) => renderToStaticMarkup(createElement(List, {
    scene, found: id ? shop.nodes.filter((n) => n.id === id) : undefined, describe: (n) => n.name, onPick: () => {},
  }));
  expect(list()).toContain("Outside this instance");
  expect(list()).toContain("Something still calls it");
  const only = list("api");
  expect(only).toContain("1 match");
  expect(only).not.toContain('data-row="web"');
  expect(only).toContain("No telemetry seen");
  expect(only).toContain("50/s");
  expect(only).toContain("10% fail");
  expect(list("outside")).toContain('<span class="av-row-number"></span>');
});

test("neighbouring failure labels stay put as the percentages fluctuate", () => {
  const routes = new Map<string, Route>();
  for (const [id, y] of [["one", 0], ["two", 2 * STEP]] as const) {
    const cells = Array.from({ length: 20 }, (_, i) => ({ x: i * STEP, y }));
    routes.set(id, { id, from: "caller", to: "db", points: cells, cells, rev: 1, bad: 0 });
  }
  const positions = (a: number, b: number) => Object.fromEntries(placeChips(
    [failureChip("one", a), failureChip("two", b)], routes, viewOf(HOME), 0.7, [],
  ).map(({ id, x, y }) => [id, [x, y]]));
  const before = positions(0.19, 0.21);
  expect(Object.keys(before)).toHaveLength(2);
  expect(positions(0.21, 0.19)).toEqual(before);
  expect(positions(0.09, 0.096)).toEqual(before);
});

test("the map key explains all line styles and never makes up a failure percentage", () => {
  const key = (app: App) => renderToStaticMarkup(createElement(Key, { scene: prepare(app), onClose: () => {} }));
  const withTraffic = key(shop);
  expect(withTraffic).toContain("Open connection, call rate unknown");
  expect(withTraffic).toContain("25% fail");
  expect(withTraffic).toContain("Dots move");
  expect(withTraffic).toContain("Was connected");
  expect(withTraffic).toContain("declared in Compose");
  expect(withTraffic).toContain("Carries telemetry");
  expect(key(forMap(shop, false))).not.toContain("Carries telemetry");
  expect(key({ ...shop, edges: [] })).not.toMatch(/\d+% fail/);
});

test("a shared path opens this request's failed hop ahead of a busier failing connection", () => {
  const scene = prepare({
    ...shop,
    edges: [...shop.edges, { id: "backup", from: "web", to: "db", source: "traces", rps: 30, errors: 0.25 }],
  });
  const picked = [lineOf(scene, "query")!, lineOf(scene, "backup")!];
  expect(pickedEdges(picked).map((e) => e.id)).toEqual(["backup", "query"]);
  const path = { nodes: ["api", "db"], edges: ["query"], wrong: { edge: "query" } };
  expect(pickedEdges(picked, path).map((e) => e.id)).toEqual(["query", "backup"]);
});
