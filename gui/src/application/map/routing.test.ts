import { describe, expect, test } from "vitest";
import type { App } from "../model";
import { fitted, HOME, viewOf } from "./camera";
import { broken, dense, every, flat60, groups, plain } from "../../../test/application/samples";
import { flaws } from "../../../test/application/flaws";
import { APP as SHOP } from "../../../test/application/shop";
import { dotsFor } from "./flow";
import { isBusy, MOST_LINES, shownLines } from "./density";
import { HALF, meet } from "./geometry";
import { settle, tidy } from "./layout";
import { prepare } from "./prepare";
import { isFailing } from "../shared/words";
import { crossings, hitOrder, lengthOf, pieces, Router, routingKey, STEP, trace, type Route } from "./routing";
import { layout } from "./world";
import { bodyBox, extent, labelBox, titleBox } from "./boxes";
import { chipBox, chipGrid, placeChips } from "./chips";

const home = viewOf(HOME);
test("a required rate and p95 can slide along a short line to clear both labels", () => {
  const cells = [-1, 0, 1, 2].map((i) => ({ x: i * STEP, y: 0 }));
  const route: Route = { id: "line", from: "api", to: "orders", cells, points: cells, rev: 1, bad: 0 };
  const note = { id: route.id, text: "1.4/s · 11% fail · p95 1.23 s", weight: 100, must: true };
  const { width, height } = chipBox(note.text, 1);
  const left = { x: -width, y: -30, width: width * 0.25, height: 60 };
  const right = { x: width * 0.37, y: -30, width: 120, height: 60 };
  const [p] = placeChips([note], new Map([[route.id, route]]), home, 1, [left, right]);
  const box = { x: p!.x - width / 2, y: p!.y - height / 2, width, height };
  expect(meet(left, box) || meet(right, box)).toBe(false);
  expect(Math.abs(p!.x)).toBeLessThan(width / 2);
  expect(Math.abs(p!.y)).toBeLessThanOrEqual(height / 2);

  // No clear space at all. Keep the words clear at the expense of a
  // corner of the block, and drop optional labels as usual.
  const tight = [{ ...left, width, block: true }, { ...right, x: 10 }];
  const short = new Map([[route.id, { ...route, cells: cells.slice(0, 3) }]]);
  expect(placeChips([{ ...note, must: false }], short, home, 1, tight)).toEqual([]);
  expect(placeChips([note], short, home, 1, tight)[0]!.x + width / 2).toBeLessThanOrEqual(10);
});

test("a route buried between two other paths gets the first click on their shared stretch", () => {
  const { lines, routes } = routed(SHOP);
  const cells = [[0, 1, 2, 3], [0, 1, 4], [2, 3, 5]];
  const paths = new Map(cells.map((xs, i) => [routes[i]!.id, { ...routes[i]!, cells: xs.map((x) => ({ x, y: 0 })) }]));
  const order = hitOrder(lines.slice(0, 3), paths);
  expect(order.at(-1)).toBe(lines[0]);
});

function routed(app: App, wide = 1.3) {
  const scene = prepare(app), places = tidy(scene, wide), world = layout(scene, places), lines = scene.lines.filter((l) => !l.plumbing), router = new Router();
  return { scene, places, world, lines, router, routes: router.route(world, lines) };
}

describe.each<[string, App]>([["shop", SHOP], ["plain", plain()], ["broken", broken()], ["every", every()], ["9 on 3 stores", dense()], ["6 of 10", groups(6)], ["20 of 3", groups(20, 3)], ["60 in one", flat60()]])("the lines of %s", (name, app) => {
  const { scene, world, lines, routes } = routed(app);
  test("are all there, from wall to wall, at right angles", () => {
    expect(routes.map((r) => r.id)).toEqual(lines.map((l) => l.id));
    for (const r of routes) {
      const a = world.at.get(r.from)!, b = world.at.get(r.to)!, first = r.points[0]!, last = r.points.at(-1)!;
      expect(Math.abs(first.x - a.x)).toBe(HALF);
      expect(Math.abs(last.x - b.x)).toBe(HALF);
      expect(Math.abs(last.y - b.y)).toBeLessThan(HALF);
      r.points.slice(1).forEach((p, i) => expect(p.x === r.points[i]!.x || p.y === r.points[i]!.y).toBe(true));
    }
  });
  test("go through no block", () => {
    // One assertion: one for each of these points is what takes the time.
    const through = new Set<string>();
    for (const r of routes) for (const p of dots(r.points)) for (const n of world.nodes) if (n.item.id !== r.from && n.item.id !== r.to && Math.abs(p.x - n.x) < HALF && Math.abs(p.y - n.y) < HALF) through.add(`${r.id} through ${n.item.id}`);
    expect([...through]).toEqual([]);
  });
  test("cross no name and hide behind no block on first look", () => {
    // The largest single group reveals lines one block at a time. Its labels
    // still have to fit, and every line must be reachable by pointing.
    let drawn = routes;
    if (name === "60 in one") {
      const quiet = isBusy(scene, world, false), router = new Router();
      drawn = router.route(world, shownLines(lines, quiet, {}));
      expect(drawn).toHaveLength(0);
      const seen = new Set<string>();
      for (const { id: item } of scene.items) {
        const own = shownLines(lines, quiet, { item });
        expect(own.every((l) => l.from === item || l.to === item)).toBe(true);
        for (const r of router.route(world, own)) seen.add(r.id);
      }
      expect(seen).toEqual(new Set(lines.map((l) => l.id)));
    }
    const f = flaws(world, drawn, home, fitted(extent(world, home), 830, 620)!.zoom);
    expect(f.covered).toEqual([]);
    expect(f.overlap).toEqual([]);
    expect(f.crossed).toEqual([]);
    expect(f.hidden).toEqual([]);
  });
});
/** Points all along a way. */
const dots = (points: readonly { x: number; y: number }[]) => points.slice(1).flatMap((b, i) => { const a = points[i]!, n = Math.ceil(Math.hypot(b.x - a.x, b.y - a.y) / 0.1); return Array.from({ length: n + 1 }, (_, k) => ({ x: a.x + ((b.x - a.x) * k) / n, y: a.y + ((b.y - a.y) * k) / n })); });

/** Pairs, one failing and one not, that run along the same way for more than a corner. */
function shared(routes: readonly Route[], failing: ReadonlySet<string>): string[] {
  const steps = (r: Route) => r.cells.slice(1).map((c, i) => { const p = r.cells[i]!; return [Math.min(c.x, p.x), Math.min(c.y, p.y), c.x === p.x].join(" "); }), of = new Map(routes.map((r) => [r.id, new Set(steps(r))])), out: string[] = [];
  for (const a of routes) for (const b of routes) if (failing.has(a.id) && !failing.has(b.id) && [...of.get(a.id)!].filter((s) => of.get(b.id)!.has(s)).length > 1) out.push(`${a.id} on ${b.id}`);
  return out;
}
describe("lines that fail", () => {
  const { lines, routes, world } = routed(SHOP), failing = new Set(lines.filter(isFailing).map((l) => l.id));
  test("never run along those that do well", () => {
    expect(failing.size).toBeGreaterThan(3);
    expect(shared(routes, failing)).toEqual([]);
  });
  test("come in at a point of their own", () => {
    for (const a of routes) for (const b of routes) if (a.to === b.to && failing.has(a.id) && !failing.has(b.id)) { const p = a.points.at(-1)!, q = b.points.at(-1)!; expect(Math.hypot(p.x - q.x, p.y - q.y), `${a.id} and ${b.id}`).toBeGreaterThanOrEqual(STEP); }
  });
  test("have their share on a stretch of their own, and on nothing else", () => {
    for (const zoom of [0.5, 0.72, 1]) {
      const taken = [...world.nodes.flatMap((n) => [bodyBox(n, home), labelBox(n, world, home, zoom)]), ...world.plates.map((p) => titleBox(p, world.nodes, home, zoom)!)];
      const chips = placeChips([...failing].map((id) => ({ id, text: "13% fail", weight: 1 })), new Map(routes.map((r) => [r.id, r])), home, zoom, taken), boxes = chips.map((c) => { const { width, height } = chipBox(c.text, zoom); return { x: c.x - width / 2, y: c.y - height / 2, width, height }; });
      expect(chips.length).toBeGreaterThanOrEqual(2);
      boxes.forEach((b, i) => { for (const o of [...taken, ...boxes.slice(0, i)]) expect(meet(b, o)).toBe(false); });
    }
  });
});
test("only lines that have nothing to do with each other are parted where they cross", () => {
  const { routes } = routed(SHOP), at = crossings(routes, () => true);
  expect(at.length).toBeGreaterThan(0);
  for (const c of at) expect(Number.isFinite(c.at.x + c.at.y)).toBe(true);
});

describe("an update", () => {
  test("reuses a route after the grid grows and checks new blocks against its new offsets", () => {
    const { world, lines, router, routes } = routed(plain("declared"));
    const wider = { ...world, x: world.x - 5, w: world.w + 50 };
    expect(router.route(wider, lines).map((r) => r.points)).toEqual(routes.map((r) => r.points));
    expect(router.routed).toBe(0);
    const long = routes.toSorted((a, b) => b.cells.length - a.cells.length)[0]!;
    const point = long.cells[Math.floor(long.cells.length / 2)]!;
    const extra = { ...point, item: { ...world.nodes[0]!.item, id: "extra" } };
    const next = { ...wider, w: wider.w + 20, nodes: [...wider.nodes, extra], at: new Map(wider.at).set("extra", extra) };
    const changed = router.route(next, lines).find((r) => r.id === long.id)!;
    expect(changed.points).not.toBe(long.points);
    expect(changed.cells.some((p) => p.x === point.x && p.y === point.y)).toBe(false);
  });
  test("of numbers and states works out no line again", () => {
    const { places, lines, router, routes } = routed(SHOP);
    const next = prepare({ ...structuredClone(SHOP), nodes: SHOP.nodes.map((n) => ({ ...n, status: "failing" })), edges: SHOP.edges.map((e) => ({ ...e, rps: 99 })) }), again = router.route(layout(next, settle(next, places)), next.lines.filter((l) => !l.plumbing));
    expect(router.routed).toBe(0);
    expect(again.map((r) => r.points)).toEqual(routes.map((r) => r.points));
    again.forEach((r, i) => { expect(r.points).toBe(routes[i]!.points); expect(r.rev).toBe(routes[i]!.rev); });
    expect(again).toHaveLength(lines.length);
  });
  test("that brings up reasons moves no line", () => {
    for (const app of [SHOP, dense(), groups(6), every(), plain()]) {
      const { places, router, routes } = routed(app), next = prepare({ ...app, nodes: app.nodes.map((n) => ({ ...n, status: "failing", reason: "out of memory" })) });
      expect(router.route(layout(next, settle(next, places)), next.lines.filter((l) => !l.plumbing)).map((r) => r.points)).toEqual(routes.map((r) => r.points));
    }
  });
  test("that makes a line fail takes it away from those that do well, and moves no other", () => {
    const { places, router, routes } = routed(SHOP), bad = "storefront/orders>storefront/postgres", next = prepare({ ...SHOP, edges: SHOP.edges.map((e) => (e.id === bad ? { ...e, errors: 0.4 } : e)) }), lines = next.lines.filter((l) => !l.plumbing), again = router.route(layout(next, settle(next, places)), lines);
    expect(shared(again, new Set(lines.filter(isFailing).map((l) => l.id)))).toEqual([]);
    expect(again.filter((r) => r.points !== routes.find((o) => o.id === r.id)!.points).length).toBeLessThanOrEqual(3);
  });
  test("that takes one away leaves the others alone", () => {
    const { places, router, routes } = routed(SHOP), next = prepare({ ...SHOP, nodes: SHOP.nodes.filter((n) => n.id !== "storefront/redis") });
    const again = router.route(layout(next, settle(next, places)), next.lines.filter((l) => !l.plumbing));
    expect(router.routed).toBe(0);
    for (const r of again) expect(r).toBe(routes.find((o) => o.id === r.id));
  });
  test("that adds one works out only its lines", () => {
    const small = { ...SHOP, nodes: SHOP.nodes.filter((n) => n.id !== "storefront/redis") }, scene = prepare(SHOP), places = tidy(scene), less = prepare(small), router = new Router();
    const before = router.route(layout(less, places), less.lines.filter((l) => !l.plumbing)), after = router.route(layout(scene, settle(scene, places)), scene.lines.filter((l) => !l.plumbing));
    const own = scene.lines.filter((l) => !l.plumbing && (l.from === "storefront/redis" || l.to === "storefront/redis")).length;
    expect(router.routed).toBeGreaterThanOrEqual(own);
    // Those that ran where it stands now have to make way; no other.
    const redis = scene.items.find((i) => i.id === "storefront/redis")!, at = layout(scene, places).at.get(redis.id)!;
    for (const r of after) { const old = before.find((o) => o.id === r.id); if (old && old.points !== r.points) expect(old.cells.some((c) => Math.hypot(c.x - at.x, c.y - at.y) < 1.8), r.id).toBe(true); }
  });
});

test("a missing end is no line, and no error", () => {
  const { world } = routed(plain());
  expect(new Router().route(world, [{ id: "x", from: "notes/web", to: "gone", source: "sockets", plumbing: false, edges: [] }])).toEqual([]);
  expect(new Router().route({ ...world, nodes: [], plates: [], at: new Map() }, [])).toEqual([]);
});
test("Compose dependencies remain declared when services stop or disappear", () => {
  const app = plain("declared"), { router, routes, places } = routed(app);
  for (const status of ["stopped", "absent", "failing"] as const) {
    const scene = prepare({ ...app, nodes: app.nodes.map((n) => n.name === "db" ? { ...n, status } : n) });
    const world = layout(scene, settle(scene, places));
    expect(scene.lines).toHaveLength(app.edges.length);
    for (const l of scene.lines) {
      expect(l.source).toBe("declared");
      expect(l.rps).toBeUndefined();
      expect(l.past).toBe(false);
      expect(isFailing(l)).toBe(false);
    }
    expect(router.route(world, scene.lines).map((r) => r.points)).toEqual(routes.map((r) => r.points));
    expect(router.routed).toBe(0);
  }
});
test("sixty containers and their lines are worked out at once", () => {
  const start = performance.now();
  routed(flat60());
  expect(performance.now() - start).toBeLessThan(1500);
});
test("the path and what travels along it agree", () => {
  const [r] = routed(SHOP).routes, line = pieces(r!.points);
  expect(trace(r!.points, home)).toMatch(/^M-?[\d.]+ -?[\d.]+L/);
  expect(lengthOf(line)).toBeLessThanOrEqual(lengthOf(r!.points) + 1e-9);
  expect(line[0]).toEqual(r!.points[0]);
  expect(line.at(-1)).toEqual(r!.points.at(-1));
});

test("dots stand for traffic only, and keep their number while it wavers", () => {
  expect(dotsFor(0, 5)).toBe(0);
  expect(dotsFor(Number.NaN, 5)).toBe(0);
  expect(dotsFor(0.05, 2)).toBe(1);
  expect(dotsFor(1e6, 40)).toBe(4);
  const now = dotsFor(20, 7);
  for (const rps of [16, 18, 22, 24]) expect(dotsFor(rps, 7, now)).toBe(now);
});
test("only traces say that calls fail, and numbers of many connections are weighed", () => {
  expect(isFailing({ source: "sockets", errors: 1 })).toBe(false);
  const s = prepare({ groups: [{ id: "g", name: "g", kind: "compose" }], nodes: ["a", "b", "c"].map((id) => ({ id, name: id, group: id === "c" ? undefined : "g", kind: "service", status: "running" })), edges: [{ id: "1", from: "a", to: "c", source: "traces", rps: 90, errors: 0, p95: 5 }, { id: "2", from: "b", to: "c", source: "traces", rps: 10, errors: 0.5, p95: 9 }] }, new Set(["g"]));
  expect(s.lines).toHaveLength(1);
  expect(s.lines[0]).toMatchObject({ source: "traces", rps: 100, errors: 0.05 });
  expect(s.lines[0]!.p95).toBeUndefined();
});

test("an observed connection never inherits a number, even on a collapsed map", () => {
  const app: App = {
    groups: [{ id: "g", name: "app", kind: "compose" }],
    nodes: ["a", "b", "c"].map((id) => ({ id, name: id, group: id === "c" ? undefined : "g", kind: "service", status: "running" })),
    edges: [
      { id: "1", from: "a", to: "c", source: "sockets", rps: 42, errors: 1, p95: 999 },
      { id: "2", from: "b", to: "c", source: "declared" },
    ],
  };
  const groups = new Set(["g"]), merged = () => prepare(app, groups).lines[0]!;
  for (const line of [prepare(app).lines[0]!, merged()]) {
    expect(line.source).toBe("sockets");
    expect([line.rps, line.errors, line.p95]).toEqual([undefined, undefined, undefined]);
  }
  app.nodes[0]!.status = "stopped";
  expect(merged().past).toBe(true);
  app.edges.push({ id: "3", from: "b", to: "c", source: "traces", errors: 0.2, p95: 15, rps: 8 });
  expect(merged()).toMatchObject({ source: "traces", errors: 0.2, p95: 15, rps: 8 });
  app.edges.push({ id: "4", from: "a", to: "c", source: "traces", rps: 2 });
  const line = merged();
  expect(line.rps).toBe(10);
  expect(line.p95).toBeUndefined();
  expect(line.errors).toBeUndefined();
});

test("a 60-container map can show all 200 connections and reuse their geometry through new measurements", () => {
  const app = flat60();
  app.edges = Array.from({ length: 200 }, (_, i) => ({
    id: String(i), source: "traces", rps: i + 1, errors: i % 10 === 0 ? 0.2 : 0,
    from: app.nodes[i % 60]!.id, to: app.nodes[(i + 1 + Math.floor(i / 60) * 7) % 60]!.id,
  }));
  const { world, lines, routes, places, router } = routed(app);
  expect(isBusy(prepare(app), world, false)).toBe(true);
  expect(shownLines(lines, true, {})).toHaveLength(20);
  expect(shownLines(lines, false, {})).toHaveLength(200);
  expect(routes.length).toBeLessThanOrEqual(MOST_LINES);
  expect(routes).toHaveLength(200);
  const updated = prepare({ ...app, nodes: app.nodes.map((n) => ({ ...n, cpu: 50 })), edges: app.edges.map((e) => ({ ...e, rps: e.rps! * 1.1, p95: 41 })) });
  const next = layout(updated, settle(updated, places));
  expect(routingKey(world, lines)).toBe(routingKey(next, updated.lines));
  expect(router.route(next, updated.lines).every((route, i) => route.points === routes[i]!.points)).toBe(true);
  const paths = new Map(routes.map((r) => [r.id, r])), grid = chipGrid(paths, home);
  // Compare the spatial index against a direct count across tile boundaries.
  for (const r of routes.slice(0, 5)) {
    const p = r.cells[Math.floor(r.cells.length / 2)]!, at = home.at(p.x, p.y);
    const b = { x: at.x - 63, y: at.y - 14, width: 126, height: 28 };
    let expected = 0;
    for (const other of routes) if (other !== r) for (const cell of other.cells) {
      const q = home.at(cell.x, cell.y);
      if (q.x > b.x && q.x < b.x + b.width && q.y > b.y && q.y < b.y + b.height) expected++;
    }
    expect(grid.over(b, r.id)).toBe(expected);
  }
});
