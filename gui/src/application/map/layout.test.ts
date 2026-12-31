import { describe, expect, test } from "vitest";
import type { App, AppNode } from "../model";
import { extent, fitWorld, reach, titleBox, TOOLS } from "./boxes";
import { fitted, FLAT, HOME, revealed, viewOf } from "./camera";
import { broken, dense, EMPTY, every, flat60, groups, long, one, plain } from "../../../test/application/samples";
import { APP as SHOP } from "../../../test/application/shop";
import { firstLayout, isBusy } from "./density";
import { GAP } from "./grid";
import { layers } from "./arrange";
import { hasGaps, settle, tidy } from "./layout";
import { restore, type MapMemory } from "./memory";
import { Router } from "./routing";
import { search } from "./search";
import { layout, type World } from "./world";
import { OUTSIDE, prepare } from "./prepare";

const SAMPLES: [string, App][] = [["shop", SHOP], ["empty", EMPTY], ["one", one()], ["plain", plain()], ["broken", broken()], ["every", every()], ["long", long()], ["dense", dense()], ["60 in one", flat60()], ["6 of 10", groups(6)], ["20 of 3", groups(20, 3)]];
const world = (app: App, wide = 1.3, closed?: ReadonlySet<string>) => { const s = prepare(app, closed); return layout(s, tidy(s, wide)); };
const where = (w: World) => Object.fromEntries(w.nodes.map((n) => [n.item.id, `${n.x} ${n.y}`]));

describe.each(SAMPLES)("a map of %s", (_name, app) => {
  // The expensive arrangement is independent of the camera angle.
  const scene = prepare(app);
  let places: ReturnType<typeof tidy> | undefined;
  const initial = () => places ??= tidy(scene);
  const original = () => layout(scene, initial());
  test.each([0.5, 1.3, 1.9])("stands without overlaps in a panel %s times as wide as high", (wide) => {
    const w = wide === 1.3 ? original() : world(app, wide);
    expect(w.nodes).toHaveLength(scene.items.length);
    for (const n of w.nodes) expect(Number.isFinite(n.x) && Number.isFinite(n.y)).toBe(true);
    expect(new Set(w.nodes.map((n) => `${n.x} ${n.y}`)).size).toBe(w.nodes.length);
    for (const a of w.plates) for (const b of w.plates) if (a !== b) expect(a.x + a.w + GAP.x <= b.x + 0.01 || b.x + b.w + GAP.x <= a.x + 0.01 || a.y + a.h + GAP.y <= b.y + 0.01 || b.y + b.h + GAP.y <= a.y + 0.01, `${a.id} and ${b.id}`).toBe(true);
  });
  test("is the same every time", () => expect(where(original())).toEqual(where(world(structuredClone(app)))));
  test("fits a panel from every angle, or has nothing to fit", () => {
    const w = original(), width = 830, height = 620, padding = 14;
    for (const a of [HOME, FLAT, { yaw: 35, pitch: 40 }]) {
      const box = extent(w, viewOf(a)), v = fitted(box, width, height, padding);
      if (!app.nodes.length) {
        expect(v).toBeUndefined();
        continue;
      }
      const { x, y, zoom } = v!;
      expect(zoom).toBeGreaterThan(0.2);
      const left = x + box.x * zoom, top = y + box.y * zoom;
      const right = width - left - box.width * zoom, bottom = height - top - box.height * zoom;
      expect(Math.min(left, top, right, bottom)).toBeGreaterThanOrEqual(padding - 1e-6);
    }
  });
  test("collapses and opens again to the same places", () => {
    const closed = prepare(app, new Set(app.groups.map((g) => g.id)));
    const again = settle(scene, settle(closed, structuredClone(initial())));
    expect(where(layout(scene, again))).toEqual(where(original()));
  });
});

test("a panel without a size fits nothing", () => {
  expect(fitted(extent(world(SHOP), viewOf(HOME)), 0, 0)).toBeUndefined();
  expect(fitted({ x: 0, y: 0, width: 0, height: 0 }, 800, 600)).toBeUndefined();
});

test("layers run from entry points to stores", () => {
  const s = prepare(plain()), l = layers(s.items, s.lines).map((x) => x.map((i) => i.name));
  expect(l[0]).toEqual(["web"]);
  expect(l.at(-1)!.sort()).toEqual(["cache", "db"]);
  expect(l.findIndex((x) => x.includes("api"))).toBeLessThan(l.length - 1);
});
test("calls run to the right, but for few", () => {
  const w = world(plain()), x = (id: string) => w.at.get(`notes/${id}`)!.x;
  expect(x("web")).toBeLessThan(x("api"));
  expect(x("api")).toBeLessThan(x("db"));
  const shop = world(SHOP), own = prepare(SHOP).lines.filter((l) => !l.plumbing && shop.at.get(l.from)!.item.group === shop.at.get(l.to)!.item.group);
  expect(own.filter((l) => shop.at.get(l.from)!.x > shop.at.get(l.to)!.x).length).toBeLessThanOrEqual(own.length * 0.15);
});
test("without a line, entry points still come first and stores last", () => {
  const w = world(plain("none")), x = (id: string) => w.at.get(`notes/${id}`)!.x;
  expect(x("web")).toBeLessThanOrEqual(x("api"));
  expect(x("api")).toBeLessThan(x("db"));
});
test("sixty in one group are a block, not a strip", () => {
  for (const app of [flat60(), { ...flat60(), edges: [] }]) {
    const [p] = world(app).plates;
    expect(p!.w / p!.h).toBeGreaterThan(0.5);
    expect(p!.w / p!.h).toBeLessThan(2.4);
  }
});
test("a long chain folds", () => {
  const nodes: AppNode[] = Array.from({ length: 24 }, (_, i) => ({ id: `n${i}`, name: `n${i}`, group: "g", kind: "service", status: "running" }));
  const [p] = world({ groups: [{ id: "g", name: "g", kind: "compose" }], nodes, edges: nodes.slice(1).map((n, i) => ({ id: `e${i}`, from: `n${i}`, to: n.id, source: "sockets" })) }).plates;
  expect(p!.w / p!.h).toBeLessThan(3);
});
test("what is outside stands apart from every platform", () => {
  const w = world(SHOP), out = w.nodes.filter((n) => n.item.group === OUTSIDE);
  expect(out).toHaveLength(1);
  for (const n of out) for (const p of w.plates) expect(n.x > p.x + p.w || n.y > p.y + p.h || n.x < p.x || n.y < p.y).toBe(true);
});

test("what is missing or unknown still has a place, and lines to nothing are left out", () => {
  const s = prepare(broken()), of = (id: string) => s.items.find((i) => i.id === id)!;
  expect(of("loose").group).toBe(of("gone/lost").group);
  expect(of("ok/odd")).toMatchObject({ form: "unknown", state: "unknown" });
  expect(of("").name).toBe("unnamed");
  expect(s.groups.map((g) => g.id)).not.toContain("empty");
  expect(s.lines.some((l) => l.to === "nowhere")).toBe(false);
  expect(s.lines.some((l) => l.from === l.to)).toBe(false);
});

describe("keeping places", () => {
  const base = prepare(SHOP), first = tidy(base);
  const without = (...ids: string[]): App => ({ ...SHOP, nodes: SHOP.nodes.filter((n) => !ids.includes(n.id)) });
  const plus = (...nodes: AppNode[]): App => ({ ...SHOP, nodes: [...SHOP.nodes, ...nodes] });
  const stay = (a: World, b: World) => { const old = where(a); for (const [id, at] of Object.entries(where(b))) if (old[id]) expect(at, id).toBe(old[id]); };

  test("the same application changes nothing at all", () => expect(settle(prepare(structuredClone(SHOP)), first)).toBe(first));
  test("camera, collapsed groups and places survive a preferences round trip", () => {
    const { closed } = firstLayout(base, 320, 620), scene = prepare(SHOP, closed);
    const saved: MapMemory = {
      camera: { ...HOME, x: -50, y: 42, zoom: 0.84, auto: false },
      collapsed: [...closed], places: tidy(scene, 0.5), lines: "pointed", plumbing: true,
    };
    const again = restore(JSON.parse(JSON.stringify(saved)));
    expect(again).toEqual(saved);
    const opened = prepare(SHOP, new Set(again.collapsed));
    expect(layout(opened, settle(opened, again.places)).beside).toBe(true);
    expect(layout(base, settle(base, again.places)).nodes).toHaveLength(SHOP.nodes.length);
  });
  test("a bad preference cannot send the camera or grid out of range", () => {
    const read = (value: unknown) => restore(value as MapMemory);
    for (const places of [{}, [], { spots: {}, plots: { one: { x: 1e8, y: 0, cols: 1, rows: 1 } } },
      { spots: { missing: { c: 0, r: 0, g: "constructor" } }, plots: {} }]) expect(read({ places })).toEqual({});
    expect(read({ camera: { ...HOME, x: 0, y: 0, zoom: 0, auto: false }, collapsed: [1], lines: "none", plumbing: "true" })).toEqual({});
  });
  test("opaque IDs are safe to store and cannot collide with collapsed groups", () => {
    const names = ["__proto__", "constructor", "toString", "@outside", "@loose", "db:\"a.b\"/2"];
    const app: App = {
      groups: names.map((id) => ({ id, name: id, kind: "compose" })),
      nodes: names.map((id) => ({ id, group: id, name: id, kind: "service", status: "running" })), edges: [],
    };
    app.nodes.push({ ...app.nodes[1]!, id: "group:__proto__" });
    const scene = prepare(app), places = tidy(scene);
    const saved = restore(JSON.parse(JSON.stringify({ places })));
    expect(saved.places).toEqual(places);
    const closed = prepare(app, new Set(["__proto__"]));
    const w = layout(closed, settle(closed, saved.places));
    expect(w.nodes).toHaveLength(app.nodes.length);
    expect(w.plates).toHaveLength(app.groups.length);
    expect(w.at.get("group:__proto__")!.item.node).toEqual(app.nodes.at(-1));
    expect(where(layout(scene, settle(scene, saved.places)))).toEqual(where(layout(scene, places)));
    expect(Object.hasOwn(places.spots, "__proto__")).toBe(true);
    expect(Object.hasOwn(places.plots, "__proto__")).toBe(true);
  });
  test("one that goes leaves its place, and gets it back", () => {
    const gone = prepare(without("storefront/redis", "payments/fraud-check")), places = settle(gone, first);
    stay(layout(base, first), layout(gone, places));
    expect(where(layout(base, settle(base, places)))).toEqual(where(layout(base, first)));
  });
  test("a group that goes and comes back stands where it stood", () => {
    const gone = prepare({ ...SHOP, nodes: SHOP.nodes.filter((n) => n.group !== "payments") }), places = settle(gone, first);
    stay(layout(base, first), layout(gone, places));
    expect(where(layout(base, settle(base, places)))).toEqual(where(layout(base, first)));
    expect(hasGaps(gone, places)).toBe(true);
    expect(hasGaps(gone, tidy(gone))).toBe(false);
  });
  const jobs = (group: string, first: number, count = 1) => prepare({
    ...SHOP, groups: [...SHOP.groups, { id: group, name: group, kind: "compose" }],
    nodes: [...SHOP.nodes, ...Array.from({ length: count }, (_, k): AppNode => ({
      id: "job-" + (first + k), name: "task", group, kind: "worker", status: "running",
    }))],
  });
  test("replacing all jobs with a smaller set leaves usable saved places", () => {
    let p = settle(jobs("batch", 0, 8), first);
    p = settle(jobs("batch", 8), p);
    expect(restore({ places: p }).places).toBe(p);
    for (let i = 9; i < 100; i++) p = settle(jobs("batch", i), p);
    expect(Object.keys(p.spots)).toHaveLength(Object.keys(first.spots).length + 1);
    stay(layout(base, first), layout(jobs("batch", 99), p));
  });
  test("limits memory for departed projects while retaining places for returning ones", () => {
    let p = first;
    for (let i = 0; i < 40; i++) p = settle(jobs("batch-" + i, i), p);
    const last = p.plots["batch-38"];
    expect(last).toBeDefined();
    expect(Object.keys(p.plots).length).toBeLessThan(40);
    expect(Object.keys(p.spots).length).toBeLessThan(Object.keys(first.spots).length + 40);
    expect(restore({ places: p }).places).toBe(p);
    expect(settle(jobs("batch-38", 38), p).plots["batch-38"]).toEqual(last);
    stay(layout(base, first), layout(jobs("batch-39", 39), p));
  });
  test("a new one moves nothing in its group", () => {
    const more = prepare(plus({ id: "storefront/cart", name: "cart", group: "storefront", kind: "service", status: "running" })), w = layout(more, settle(more, first)), old = layout(base, first);
    const offset = (x: World, id: string) => { const p = x.plates.find((q) => q.id === "storefront")!, n = x.at.get(id)!; return `${n.x - p.x} ${n.y - p.y}`; };
    for (const n of base.items.filter((i) => i.group === "storefront")) expect(offset(w, n.id), n.id).toBe(offset(old, n.id));
    expect(new Set(w.nodes.map((n) => `${n.x} ${n.y}`)).size).toBe(w.nodes.length);
  });
  test("a new group stands beside the others", () => {
    const app = plus({ id: "new/a", name: "a", group: "new", kind: "service", status: "running" }), more = prepare({ ...app, groups: [...app.groups, { id: "new", name: "new", kind: "compose" }] });
    stay(layout(base, first), layout(more, settle(more, first)));
  });
  test("changes of state and order move nothing", () => {
    const mixed = prepare({ ...SHOP, nodes: [...SHOP.nodes].reverse().map((n) => ({ ...n, status: "failing" })), edges: [...SHOP.edges].reverse() });
    expect(where(layout(mixed, settle(mixed, first)))).toEqual(where(layout(base, first)));
  });
  test("a first call that shows up later moves nothing", () => {
    const bare = prepare({ ...SHOP, edges: [] }), places = tidy(bare);
    expect(where(layout(base, settle(base, places)))).toEqual(where(layout(bare, places)));
  });
  test("a hundred comings and goings leave no two in one place", () => {
    let places = first;
    for (let i = 0; i < 100; i++) {
      const extra: AppNode[] = Array.from({ length: (i * 7) % 9 }, (_, k) => ({ id: `storefront/x${(i * 3 + k) % 14}`, name: `x${k}`, group: "storefront", kind: k % 2 ? "worker" : "database", status: "running" }));
      const scene = prepare({ ...SHOP, nodes: [...SHOP.nodes.filter((_, k) => (k + i) % 5), ...extra] });
      places = settle(scene, places);
      const w = layout(scene, places);
      expect(w.nodes).toHaveLength(scene.items.length);
      expect(new Set(w.nodes.map((n) => `${n.x} ${n.y}`)).size).toBe(w.nodes.length);
    }
  });
});

test("only crowded maps are quiet", () => {
  const busy = (app: App) => { const s = prepare(app); return isBusy(s, layout(s, tidy(s)), false); };
  expect([SHOP, plain(), groups(6), groups(20, 3)].map(busy)).toEqual([false, false, false, false]);
  expect([dense(), flat60()].map(busy)).toEqual([true, true]);
});
test("groups are collapsed at first only where there is no room for names", () => {
  const collapsedAtFirst = (...args: Parameters<typeof firstLayout>) => firstLayout(...args).closed;
  expect(collapsedAtFirst(prepare(SHOP), 830, 600).size).toBe(0);
  expect(collapsedAtFirst(prepare(groups(20, 3)), 830, 600).size).toBe(0);
  expect(collapsedAtFirst(prepare(SHOP), 320, 600).size).toBe(5);
  expect(collapsedAtFirst(prepare(flat60()), 320, 600).size).toBe(0);
  expect(collapsedAtFirst(prepare(EMPTY), 320, 600).size).toBe(0);
});

describe("the picture in the panel", () => {
  const w = world(SHOP, 830 / 654), home = viewOf(HOME), routes = new Router().route(w, prepare(SHOP).lines.filter((l) => !l.plumbing)), v = fitWorld(w, home, 830, 654, routes, undefined, TOOLS)!;
  test("is large enough for second lines at the size the panel has", () => expect(v.zoom).toBeGreaterThan(0.7));
  test("leaves the corner with the tools free", () => {
    for (const b of [...w.nodes.map((n) => reach(n, w, home, v.zoom)), ...w.plates.map((p) => titleBox(p, w.nodes, home, v.zoom)!)]) expect(b.x * v.zoom + v.x >= TOOLS.width || b.y * v.zoom + v.y >= TOOLS.height - 1).toBe(true);
  });
  test("names every group in full, and first says what is wrong in it", () => {
    for (const zoom of [0.45, 0.72, 1]) for (const p of w.plates) {
      const t = titleBox(p, w.nodes, home, zoom)!;
      expect(t.width).toBeGreaterThan(p.title!.name.length * 6);
      if (p.id === "search") expect(t.counts).toBeGreaterThan(0);
    }
  });
  test.each([[830, 300], [700, 560], [320, 240]])("keeps what is looked at in view with room around it when it gets %d by %d", (width, height) => {
    for (const n of w.nodes) {
      const b = reach(n, w, home, v.zoom), to = revealed({ must: [b], near: [] }, v, width, height), x = b.x * to.zoom + to.x, y = b.y * to.zoom + to.y;
      expect(to.zoom).toBeGreaterThanOrEqual(0.6);
      for (const room of [x, y, width - x - b.width * to.zoom, height - y - b.height * to.zoom]) expect(room, n.item.id).toBeGreaterThanOrEqual(8);
      if (height > 280) expect(Math.min(x, width - x - b.width * to.zoom), n.item.id).toBeGreaterThanOrEqual(59);
    }
  });
  test("does not move for what is in view already", () => {
    const n = w.at.get("storefront/orders")!, wide = { ...v, x: v.x + 200, y: v.y - 100 }, to = revealed({ must: [reach(n, w, home, v.zoom)], near: [] }, wide, 900, 640);
    expect(to).toEqual({ x: wide.x, y: wide.y, zoom: wide.zoom });
  });
});

test("collapsed groups stand in one straight column in a sidebar", () => {
  const closed = new Set(SHOP.groups.map((g) => g.id)), w = world(SHOP, 320 / 600, closed), home = viewOf(HOME), xs = w.nodes.map((n) => home.at(n.x, n.y).x);
  expect(w.beside).toBe(true);
  expect(Math.max(...xs) - Math.min(...xs)).toBeLessThan(20);
  expect(fitWorld(w, home, 320, 600)!.zoom).toBeGreaterThan(0.6);
});

test("a search finds names, kinds, products and images, the best first", () => {
  const names = (q: string) => search(SHOP, q)?.map((n) => n.name);
  expect(names("")).toBeUndefined();
  expect(names("zzz")).toEqual([]);
  expect(names("api")![0]).toBe("api");
  expect(names("postgres")).toEqual(expect.arrayContaining(["postgres", "ledger-db"]));
});

test("a turn keeps every ground path attached to the block at each end", () => {
  const w = world(plain());
  for (const from of [viewOf(HOME), viewOf(FLAT)]) for (const to of [viewOf({ yaw: 25, pitch: 40 }), viewOf(FLAT)]) {
    const [a, b, c, d] = to.groundFrom(from);
    for (const n of w.nodes) {
      const p = from.at(n.x, n.y), q = to.at(n.x, n.y);
      expect(a * p.x + c * p.y).toBeCloseTo(q.x, 8);
      expect(b * p.x + d * p.y).toBeCloseTo(q.y, 8);
    }
  }
});
