import { expect, test } from "vitest";
import type { App, Status } from "../model";
import { SETTLED, steady, type Fall } from "./steady";

const app = (status: Status, restarts = 12): App => ({ groups: [], edges: [], nodes: [{ id: "a", name: "a", kind: "worker", status, restarts }] });
const seen = (steps: [at: number, status: Status][], asked?: Set<string>) => {
  let falls: ReadonlyMap<string, Fall> = new Map();
  return steps.map(([at, status]) => { const s = steady(app(status), at, falls, asked); falls = s.falls; return s.app.nodes[0]!; });
};

test("one in a crash loop stays failing while it is started again", () => {
  const all = seen([[0, "failing"], [2000, "starting"], [6000, "running"], [8000, "failing"]]);
  expect(all.map((n) => n.status)).toEqual(["failing", "failing", "failing", "failing"]);
  expect(all[1]).toMatchObject({ cause: "Restarting, try 13", reason: "starting again, try 13: it failed 2 s ago" });
});
test("until it has run for a while", () => expect(seen([[0, "failing"], [SETTLED - 1, "running"], [SETTLED, "running"]]).map((n) => n.status)).toEqual(["failing", "failing", "running"]));
test("one the user started again gets a new beginning", () => expect(seen([[0, "failing"], [2000, "starting"]], new Set(["a"]))[1]!.status).toBe("starting"));
test("what did not fail is not touched", () => { const a = app("running"); expect(steady(a, 5, new Map()).app).toBe(a); });
