import { describe, expect, it } from "vitest";
import { letters, markOf, nameOf, tileOf } from "./products";

describe("product marks", () => {
  it.each(["mysql", "docker", "elastic", "elasticsearch"])("shows %s as a letter tile", (id) => {
    expect(markOf(id)).toBeUndefined();
    expect(tileOf(id)).toHaveLength(2);
  });
  it("uses the same glyph for both Node.js ids", () => {
    expect(markOf("nodejs")).toMatch(/^M/i);
    expect(markOf("node")).toBe(markOf("nodejs"));
  });
  it("treats unfamiliar ids as names", () => {
    expect(nameOf("next-database")).toBe("Next-database");
    expect(tileOf("next-database")).toBe("ND");
    expect(markOf("constructor")).toBeUndefined();
    expect(letters("")).toBe("?");
  });
});
