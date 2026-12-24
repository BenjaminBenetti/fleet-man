import { expect, it } from "vitest";
import { dropOn, inSavedOrder } from "./dnd";

const fleets = ["alpha", "beta", "delta", "gamma"].map((name) => ({ name }));
const names = fleets.map((f) => f.name);

it("keeps the default order until the first drag", () => {
  expect(inSavedOrder(fleets, undefined)).toEqual(fleets);
  expect(inSavedOrder(fleets, [])).toEqual(fleets);
});

it("restores moves in both directions by name after a refresh", () => {
  const down = dropOn(names, "alpha", "gamma");
  expect(down).toEqual(["beta", "delta", "gamma", "alpha"]);
  const up = dropOn(down, "gamma", "beta");
  const refreshed = names.map((name) => ({ name, instances: [name] }));
  expect(inSavedOrder(refreshed, up).map((f) => f.name)).toEqual(["gamma", "beta", "delta", "alpha"]);
  expect(refreshed.map((f) => f.name)).toEqual(names);
});

it("ignores missing and repeated names and leaves new fleets in default order", () => {
  const saved = ["gamma", "removed", "gamma", "alpha"];
  expect(inSavedOrder(fleets, saved).map((f) => f.name)).toEqual(["gamma", "alpha", "beta", "delta"]);
});
