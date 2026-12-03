import { describe, expect, it } from "vitest";
import type { WorkflowNotification } from "../api/proto.gen";
import { arrived, keptSeen, unread } from "./notifications";

const note = (id: string): WorkflowNotification => ({ id, fleet: "f", workflow: "w", runId: id.split("/")[0]!, stage: "tell", round: 1, message: id, at: "" });

describe("workflow notifications", () => {
  it("tells of none from before the app first heard, then of each new one", () => {
    const first = [note("b/tell/1"), note("a/tell/1")];
    expect(arrived(first, undefined)).toEqual([]);
    expect(arrived(first, first)).toEqual([]);
    const next = [note("c/tell/1"), ...first];
    expect(arrived(next, first).map((n) => n.id)).toEqual(["c/tell/1"]);
  });

  it("counts the unread, and keeps what was read while the daemon tells of it", () => {
    const all = [note("c/tell/1"), note("b/tell/1"), note("a/tell/1")];
    expect(unread(all, ["b/tell/1"]).map((n) => n.id)).toEqual(["c/tell/1", "a/tell/1"]);
    expect(keptSeen(all, ["b/tell/1"], ["a/tell/1"])).toEqual(["b/tell/1", "a/tell/1"]);
    // Read already: nothing to write.
    expect(keptSeen(all, ["b/tell/1"], ["b/tell/1"])).toBeUndefined();
    // One that fell out of the latest is let go; an unknown id is not kept.
    expect(keptSeen(all.slice(0, 2), ["a/tell/1"], ["x/tell/1"])).toEqual([]);
  });
});
