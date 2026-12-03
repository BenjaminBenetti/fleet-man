import { expect, it } from "vitest";
import type { AgentActivity, Instance, InstanceRuntime, PrRef, PrStatus } from "../api/proto.gen";
import { activity, knownActivities, prBadges } from "./instance";

it("shows questions only on a known running instance", () => {
  const rt = { agentActivity: "AGENT_ACTIVITY_WAITING_FOR_USER" } as InstanceRuntime;
  const running = { status: "INSTANCE_STATUS_RUNNING" } as Instance;
  expect(activity(running, rt, false)).toBe("question");
  expect(activity(running, rt, true)).toBe("unknown");
  expect(activity({ ...running, status: "INSTANCE_STATUS_STOPPED" }, rt, false)).toBe("idle");
});

it("keeps what an agent was known to do while it cannot be told", () => {
  let was = new Map<string, AgentActivity>();
  const step = (all: Record<string, AgentActivity>) => {
    was = knownActivities(was, Object.fromEntries(Object.entries(all).map(([k, agentActivity]) => [k, { agentActivity } as InstanceRuntime])));
    return Object.fromEntries(was);
  };
  expect(step({ a: "AGENT_ACTIVITY_UNKNOWN", b: "AGENT_ACTIVITY_WORKING" })).toEqual({ b: "AGENT_ACTIVITY_WORKING" });
  expect(step({ a: "AGENT_ACTIVITY_WAITING", b: "AGENT_ACTIVITY_UNKNOWN" })).toEqual({ a: "AGENT_ACTIVITY_WAITING", b: "AGENT_ACTIVITY_WORKING" });
  expect(step({ a: "AGENT_ACTIVITY_NOT_RUNNING" })).toEqual({ a: "AGENT_ACTIVITY_NOT_RUNNING" });
  expect(step({ b: "AGENT_ACTIVITY_UNKNOWN" })).toEqual({});
});

const status = (prs: Partial<PrRef>[], more: Partial<PrStatus> = {}): PrStatus =>
  ({ openCount: prs.length, closedCount: 0, prSignal: "PR_SIGNAL_RED", review: "PR_REVIEW_STATE_CHANGES_REQUESTED", checksPassed: 3, checksTotal: 5, checksSignal: "PR_SIGNAL_RED", ships: [], prs: prs as PrRef[], ...more }) as PrStatus;
const inst = { tag: "" } as Instance;

it("gives each PR a badge of its own", () => {
  const b = prBadges(
    inst,
    status([
      { number: 7, url: "u7", signal: "PR_SIGNAL_GREEN", review: "PR_REVIEW_STATE_APPROVED", checksPassed: 2, checksTotal: 2, checksSignal: "PR_SIGNAL_GREEN" },
      { number: 9, url: "u9", signal: "PR_SIGNAL_RED", review: "PR_REVIEW_STATE_CHANGES_REQUESTED", checksPassed: 1, checksTotal: 3, checksSignal: "PR_SIGNAL_RED" },
    ]),
  );
  expect(b.map((x) => [x.ref?.url, x.label, x.tone, x.review?.state, x.review?.tone, x.checks?.label, x.checks?.tone])).toEqual([
    ["u7", "#7", "success", "approved", "success", "2/2", "success"],
    ["u9", "#9", "danger", "changes", "danger", "1/3", "danger"],
  ]);
});

it("names the only PR PR, and a pending review grey", () => {
  const b = prBadges(inst, status([{ number: 7, url: "u7", signal: "PR_SIGNAL_YELLOW", review: "PR_REVIEW_STATE_PENDING", checksTotal: 0 }]));
  expect(b).toEqual([{ ref: expect.objectContaining({ url: "u7" }), label: "PR", tone: "warning", review: { state: "pending", word: "Waiting for a review", tone: "neutral" }, checks: undefined }]);
});

it("shows the sum when the daemon tells nothing of each PR", () => {
  const b = prBadges(inst, status([{ number: 7, url: "u7" }, { number: 9, url: "u9" }]));
  expect(b).toEqual([{ ref: undefined, label: "PRx2", tone: "danger", review: { state: "changes", word: "Changes requested", tone: "danger" }, checks: { label: "3/5", tone: "danger" } }]);
});

it("has no badges for a tagged instance or one without PRs", () => {
  expect(prBadges({ tag: "mine" } as Instance, status([{ number: 7, signal: "PR_SIGNAL_GREEN" }]))).toEqual([]);
  expect(prBadges(inst, undefined)).toEqual([]);
});

it("keeps a closed PR purple, without a review", () => {
  const b = prBadges(inst, status([{ number: 7, url: "u7", state: "PR_STATE_MERGED", signal: "PR_SIGNAL_PURPLE" }], { openCount: 0, closedCount: 1, review: "PR_REVIEW_STATE_UNSPECIFIED" }));
  expect(b.map((x) => [x.label, x.tone, x.review])).toEqual([["PR", "merged", undefined]]);
});
