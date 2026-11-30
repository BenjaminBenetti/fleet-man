import { describe, expect, it } from "vitest";
import { beside, trimSeparators } from "./menuLayout";

describe("beside", () => {
  it("goes right while there is room", () => {
    expect(beside({ left: 100, right: 300 }, 200, 800, "right")).toEqual({ x: 302, side: "right" });
  });
  it("flips at the edge of the window", () => {
    expect(beside({ left: 560, right: 760 }, 200, 800, "right")).toEqual({ x: 358, side: "left" });
  });
  it("goes on to the left once it flipped, off the menu it came from", () => {
    expect(beside({ left: 358, right: 558 }, 200, 800, "left")).toEqual({ x: 156, side: "left" });
  });
  it("turns back at the left edge", () => {
    expect(beside({ left: 100, right: 300 }, 200, 800, "left")).toEqual({ x: 302, side: "right" });
  });
  it("keeps its side where neither has room", () => {
    expect(beside({ left: 100, right: 300 }, 200, 350, "right").side).toBe("right");
  });
});

describe("trimSeparators", () => {
  it("drops those at the ends, in submenus too", () => {
    const a = { label: "a" };
    const sep = { separator: true };
    expect(trimSeparators<{ label?: string; separator?: boolean; items?: object[] }>([sep, a, sep, { label: "b", items: [sep, a] }, sep] as never)).toEqual([a, sep, { label: "b", items: [a] }]);
  });
});
