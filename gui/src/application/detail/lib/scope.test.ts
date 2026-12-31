import { describe, expect, it } from "vitest";
import type { AppNode, Status } from "../../model";
import { logScope, previewLog, subscription } from "./scope";

describe("log scope", () => {
  const all = ["a", "b", "c"];
  it("defaults to the selected item or all available logs", () => {
    expect(logScope(all, "a")).toEqual(["a"]);
    expect(logScope(all)).toEqual(all);
    expect(logScope(all, "a", "all")).toEqual(all);
    expect(logScope(all, "a", ["b", "c"])).toEqual(["b", "c"]);
  });
  it("leaves out removed containers and returns to the original scope when all leave", () => {
    expect(logScope(["a", "b"], "a", ["b", "c"])).toEqual(["b"]);
    expect(logScope(["a"], "a", ["b", "c"])).toEqual(["a"]);
    expect(logScope(["a"], undefined, ["b", "c"])).toEqual(["a"]);
  });
  it("requests a preview only for a problem or a stopped container", () => {
    const statuses: Status[] = ["running", "starting", "unhealthy", "failing", "stopped", "completed", "absent"];
    const node = (status: Status): AppNode => ({ id: "a", name: "a", kind: "service", status });
    expect(statuses.filter((status) => previewLog(node(status)))).toEqual(["unhealthy", "failing", "stopped"]);
  });
  it("keeps a subscription through reorderings and never requests unavailable logs", () => {
    const can = (id: string) => id !== "b";
    expect(subscription(all, { can })).toEqual(subscription(["c", "a"], { can }));
    expect(JSON.parse(subscription(["a\nb", "b"], { can }))).toEqual(["a\nb"]);
    expect(subscription(all, {})).toEqual("[]");
  });
});
