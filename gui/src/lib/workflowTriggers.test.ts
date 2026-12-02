import { describe, expect, it } from "vitest";
import type { Trigger } from "../api/proto.gen";
import { addLink, assignable, linksToSend, pendingClash, removeLink, replaceLink, retargetText, targetText, triggerRows, type TriggerLink } from "./workflowTriggers";

const trigger = (p: Partial<Trigger>): Trigger => ({ name: "", type: "schedule", agentNames: [], prompt: "", cron: "", webhookName: "", filterType: "", regex: "", jsonPath: "", jsonValue: "", disabled: false, script: "", workflow: "", ...p });

const nightly = trigger({ name: "nightly", cron: "0 2 * * *", prompt: "Sweep.", disabled: true, agentNames: ["coordinator"] });
const weekly = trigger({ name: "weekly", type: "bash", cron: "0 9 * * 1", script: "test -s q", workflow: "Other" });
const mine = trigger({ name: "mine", type: "webhook", webhookName: "mail", workflow: "Visit requests" });
const fleet = [nightly, weekly, mine];
const inbound = trigger({ name: "inbound", type: "webhook", webhookName: "in", filterType: "regex", regex: "visit" });

describe("workflow triggers", () => {
  it("lists the stored triggers of a saved workflow, then the pending ones", () => {
    const links: TriggerLink[] = [{ attach: "nightly", was: nightly }, { create: inbound }];
    const rows = triggerRows(fleet, "Visit requests", links);
    expect(rows.map((r) => [r.name, r.pending ?? "stored", r.problem ?? ""])).toEqual([
      ["mine", "stored", ""],
      ["nightly", "attach", ""],
      ["inbound", "create", ""],
    ]);
    expect(rows[1]!.was).toBe('agent "coordinator"');
    // A new workflow has no stored triggers: a stored one never starts it.
    expect(triggerRows(fleet, undefined, []).length).toBe(0);
  });

  it("shows an assigned trigger as the fleet has it now, its own fields kept", () => {
    const edited = { ...nightly, cron: "30 3 * * *", prompt: "Twice." };
    const [row] = triggerRows([edited], undefined, [{ attach: "nightly", was: nightly }]);
    expect(row!.trigger).toBe(edited);
    expect(row!.problem).toBeUndefined();
  });

  it("marks a pending change that can no longer be saved as confirmed", () => {
    const links: TriggerLink[] = [{ attach: "nightly", was: nightly }, { attach: "weekly", was: weekly }, { create: inbound }];
    const now = [{ ...nightly, agentNames: ["notifier"] }, trigger({ name: "inbound", cron: "0 1 * * *", agentNames: ["x"] })];
    const rows = triggerRows(now, "Visit requests", links);
    expect(rows.map((r) => r.problem)).toEqual([
      'Now starts agent "notifier", not what you agreed to replace: remove it and assign it again',
      "Deleted elsewhere: it can no longer be assigned",
      'A trigger named "inbound" was added elsewhere: rename this one',
    ]);
  });

  it("drops a pending assignment another editor made meanwhile", () => {
    const rows = triggerRows([{ ...nightly, agentNames: [], workflow: "Visit requests" }], "Visit requests", [{ attach: "nightly", was: nightly }]);
    expect(rows.map((r) => [r.name, r.pending])).toEqual([["nightly", undefined]]);
  });

  it("offers the triggers that start something else and are not pending", () => {
    expect(assignable(fleet, "Visit requests", []).map((t) => t.name)).toEqual(["nightly", "weekly"]);
    expect(assignable(fleet, "Visit requests", [{ attach: "weekly", was: weekly }]).map((t) => t.name)).toEqual(["nightly"]);
    expect(assignable(fleet, undefined, []).map((t) => t.name)).toEqual(["nightly", "weekly", "mine"]);
  });

  it("says what assigning replaces and what it keeps", () => {
    expect(retargetText(nightly, '"Visit requests"')).toBe(
      '"nightly" starts agent "coordinator". Assigned to "Visit requests", it starts that instead, and no longer starts that agent. Its schedule, prompt, paused state and name stay as they are. Nothing changes in the fleet until you save the workflow.',
    );
    expect(retargetText(weekly, "this workflow")).toContain('A trigger starts one workflow: assigned to this workflow, it no longer starts "Other". Its schedule and script, prompt, enabled state');
    expect(targetText({ workflow: "", agentNames: ["a", "b"] })).toBe('agents "a" and "b"');
  });

  it("keeps one link per trigger, in place when replaced", () => {
    let links: TriggerLink[] = [];
    links = addLink(links, { attach: "nightly", was: nightly });
    links = addLink(links, { create: inbound });
    links = addLink(links, { attach: "nightly", was: { ...nightly, prompt: "later" } });
    expect(links.map((l) => ("attach" in l ? l.attach : l.create.name))).toEqual(["inbound", "nightly"]);
    links = replaceLink(links, "inbound", { create: { ...inbound, name: "inbound-mail" } });
    expect(links.map((l) => ("attach" in l ? l.attach : l.create.name))).toEqual(["inbound-mail", "nightly"]);
    expect(removeLink(links, "nightly").length).toBe(1);
    expect(pendingClash(links, " nightly ")).toBe('A trigger named "nightly" is already pending here');
    expect(pendingClash(links, "inbound-mail", "inbound-mail")).toBe("");
  });

  it("sends an assignment with the target it was confirmed with", () => {
    expect(linksToSend([{ attach: "nightly", was: nightly }, { create: inbound }])).toEqual([{ attach: "nightly", was: nightly }, { create: inbound }]);
  });
});
