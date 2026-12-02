import { describe, expect, it } from "vitest";
import { layoutShape } from "./dockLayout";

const leaf = (views: string[], size: number, activeView?: string) => ({ type: "leaf", data: { views, activeView, id: views[0] }, size });

describe("layoutShape", () => {
  it("reads the groups, their sizes and the panels they show", () => {
    const shape = layoutShape({
      grid: {
        root: { type: "branch", size: 800, data: [leaf(["explorer"], 300), { type: "branch", size: 900, data: [leaf(["dashboard", "group|f|g|i"], 500, "group|f|g|i"), leaf(["inspector"], 300)] }] },
        width: 1200,
        height: 800,
        orientation: "HORIZONTAL",
      },
      panels: { explorer: { title: "Explorer" }, dashboard: { title: "Dashboard" }, "group|f|g|i": { title: "g · i" }, inspector: {} },
      popoutGroups: [{}],
    });
    expect(shape.panels).toBe(4);
    expect(shape.windows).toBe(1);
    expect(shape.floating).toBe(0);
    expect(shape.aspect).toBe(1.5);
    expect(shape.root).toEqual({
      kind: "split",
      size: 800,
      row: true,
      children: [
        { kind: "leaf", size: 300, titles: ["Explorer"] },
        {
          kind: "split",
          size: 900,
          row: false,
          children: [
            { kind: "leaf", size: 500, titles: ["g · i", "Dashboard"] },
            { kind: "leaf", size: 300, titles: ["inspector"] },
          ],
        },
      ],
    });
  });

  it("takes a split of one for what it holds", () => {
    const shape = layoutShape({ grid: { root: { type: "branch", size: 10, data: [leaf(["a"], 5)] }, orientation: "VERTICAL" }, panels: { a: {} } });
    expect(shape.root).toEqual({ kind: "leaf", size: 10, titles: ["a"] });
  });

  it("leaves out what it does not know", () => {
    expect(layoutShape(undefined)).toEqual({ root: undefined, aspect: 1.6, panels: 0, windows: 0, floating: 0 });
    expect(layoutShape({ grid: { root: { type: "branch", data: [{ type: "leaf", data: { views: [] } }, 3] } } }).root).toBeUndefined();
  });
});
