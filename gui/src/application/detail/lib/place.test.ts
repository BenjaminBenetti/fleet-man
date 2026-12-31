import { describe, expect, it } from "vitest";
import { placeFor, sizeFor } from "./place";

describe("placeFor", () => {
  it("goes beside a wide map, below a narrow one, over a sidebar", () => {
    expect([[1280, 800], [830, 700], [320, 700], [830, 300], [600, 300]].map(([w, h]) => placeFor(w!, h!))).toEqual(["beside", "below", "cover", "beside", "cover"]);
  });
  it("leaves room for both", () => {
    expect(sizeFor("beside", 1000, 0.95)).toBe(740);
    expect(sizeFor("beside", 1000, 0.01)).toBe(340);
    expect(sizeFor("below", 300, 0.01)).toBe(150);
  });
});
