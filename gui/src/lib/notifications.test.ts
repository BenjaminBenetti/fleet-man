import { afterEach, describe, expect, it, vi } from "vitest";
import type { WorkflowNotification } from "../api/proto.gen";
import { announce, arrived, keptSeen, unread } from "./notifications";

const note = (id: string): WorkflowNotification => ({ id, fleet: "f", workflow: "w", runId: id.split("/")[0]!, stage: "tell", round: 1, message: id, at: "", questionId: "" });

describe("workflow notifications", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("uses workflow preferences and opens the exact episode that was clicked", () => {
    const shown: Desktop[] = [];
    class Desktop {
      onclick?: () => void;
      constructor(readonly title: string, readonly options: NotificationOptions) { shown.push(this); }
    }
    vi.stubGlobal("Notification", Desktop);
    const open = vi.fn();
    const history = [note("r/tell/1")];
    const question = { ...note("r/review/2/question/abc"), questionId: "abc", stage: "review", round: 2, message: "Waiting for user" };
    const next = [question, ...history];
    announce(history, undefined, true, open);
    announce(next, history, false, open);
    announce(next, undefined, true, open);
    announce(next, history, true, open);
    announce(next, next, true, open);
    expect(shown).toHaveLength(1);
    expect(shown[0]?.options).toEqual({ body: "Waiting for user", tag: question.id });
    shown[0]?.onclick?.();
    expect(open).toHaveBeenCalledExactlyOnceWith(question);
    expect(unread(next, [history[0]!.id])).toEqual([question]);
  });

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
