import { expect, it } from "vitest";
import { tabText, withTabName } from "./tabs";

it("names the instance as it is called now", () => {
  const ref = { fleet: "f", instance: "dog-2" };
  expect(tabText("main · dog-2", ref, "Doggo")).toBe("main · Doggo");
  expect(tabText("dog-2 logs", ref, "Doggo")).toBe("Doggo logs");
  expect(tabText("Settings", undefined, "")).toBe("Settings");
  expect(tabText("main · dog-2", ref, "")).toBe("main · dog-2");
});

it("renames a tab and gives it its own title back", () => {
  const names = withTabName({}, "group:a", "  build  ");
  expect(names).toEqual({ "group:a": "build" });
  expect(withTabName(names, "group:b", "tests")).toEqual({ "group:a": "build", "group:b": "tests" });
  expect(withTabName(names, "group:a", "")).toEqual({});
  expect(withTabName(names, "group:a", "   ")).toEqual({});
  expect(names).toEqual({ "group:a": "build" });
});
