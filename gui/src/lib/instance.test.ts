import { expect, it } from "vitest";
import type { AgentActivity, InstanceRuntime } from "../api/proto.gen";
import { knownActivities } from "./instance";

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
