import { describe, expect, it } from "vitest";
import { fromLayout, insertBeside, layoutPanes, leaf, leaves, removeLeaf, sameTree, stack, toLayout, type Tree } from "./splitTree";

describe("tmux layouts", () => {
  it("reads a TUI layout without the list's pane", () => {
    const t = fromLayout("ff4a,143x40,0,0{42x40,0,0,0,50x40,43,0,1,49x40,94,0[49x19,94,0,2,49x20,94,20,3]}", ["a", "b", "c"]);
    expect(t.kind).toBe("split");
    expect(leaves(t)).toEqual(["a", "b", "c"]);
    if (t.kind !== "split") return;
    expect(t.dir).toBe("row");
    expect(t.children[1]).toMatchObject({ kind: "split", dir: "column" });
  });

  it("stacks what does not fit the sessions", () => {
    expect(fromLayout("", ["a", "b"])).toEqual(stack(["a", "b"]));
    expect(fromLayout("bb62,159x48,0,0{79x48,0,0,0,79x48,80,0,1}", ["a", "b"])).toEqual(stack(["a", "b"]));
  });

  const trees: Tree[] = [
    leaf("a"),
    stack(["a", "b", "c"]),
    { kind: "split", dir: "row", children: [leaf("a"), leaf("b")], weights: [0.3, 0.7] },
    {
      kind: "split", dir: "row", weights: [0.4, 0.6],
      children: [leaf("a"), { kind: "split", dir: "column", weights: [0.25, 0.75], children: [leaf("b"), leaf("c")] }],
    },
    {
      kind: "split", dir: "column", weights: [0.5, 0.5],
      children: [{ kind: "split", dir: "row", weights: [0.5, 0.5], children: [leaf("a"), leaf("b")] }, leaf("c")],
    },
  ];
  it.each(trees)("round-trips %#", (t) => {
    const { layout, sessions } = toLayout(t);
    expect(layoutPanes(layout)).toBe(sessions.length);
    expect(sameTree(fromLayout(layout, sessions), t)).toBe(true);
  });

  it("orders sessions by position", () => {
    const t: Tree = {
      kind: "split", dir: "row", weights: [0.5, 0.5],
      children: [{ kind: "split", dir: "column", weights: [0.5, 0.5], children: [leaf("a"), leaf("b")] }, leaf("c")],
    };
    expect(toLayout(t).sessions).toEqual(["a", "c", "b"]);
    expect(sameTree(fromLayout(toLayout(t).layout, ["a", "c", "b"]), t)).toBe(true);
  });

  it("writes cells that fill their container", () => {
    const { layout } = toLayout({ kind: "split", dir: "row", weights: [0.01, 0.01, 0.98], children: [leaf("a"), leaf("b"), leaf("c")] });
    const widths = [...layout.matchAll(/(\d+)x60,\d+,0,\d+/g)].map((m) => Number(m[1]));
    expect(widths.reduce((a, b) => a + b, 0) + 3).toBe(240);
    expect(Math.min(...widths)).toBeGreaterThanOrEqual(2);
  });
});

describe("edits", () => {
  it("flattens splits of one direction", () => {
    let t: Tree = leaf("a");
    t = insertBeside(t, "a", "right", leaf("b"));
    t = insertBeside(t, "b", "right", leaf("c"));
    expect(t).toMatchObject({ dir: "row" });
    expect(leaves(t)).toEqual(["a", "b", "c"]);
    t = insertBeside(t, "b", "top", leaf("d"));
    expect(leaves(t)).toEqual(["a", "d", "b", "c"]);
    expect(leaves(removeLeaf(t, "d")!)).toEqual(["a", "b", "c"]);
  });
  it("is gone with its last leaf", () => {
    expect(removeLeaf(leaf("a"), "a")).toBeUndefined();
  });
});
