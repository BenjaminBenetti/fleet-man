import { describe, expect, it } from "vitest";
import type { Instance, InstanceStatus } from "../../api/proto.gen";
import { ApplicationWatch, type Live } from "../streams";
import type { Sources } from "../model";
import { APP } from "../../../test/application/shop";
import { notices } from "./notices";
import { situationOf } from "./situation";

const i = (status: InstanceStatus = "INSTANCE_STATUS_RUNNING"): Instance => ({
  name: "box", status, backend: "BACKEND_TYPE_DEVCONTAINER", warnings: [], automated: false, workflowRun: "",
});
const base = new ApplicationWatch({ fleet: "qa", instance: "box" }).get();
const live = (s: Partial<Sources> = {}, extra: Partial<Live> = {}): Live => ({
  ...base, sources: { helper: "ready", engine: "own", ...s }, ...extra,
});

describe("Application before there is a map", () => {
  it("puts instance lifecycle before helper state", () => {
    expect(situationOf(undefined, base)).toEqual({ state: "no-instance" });
    expect(situationOf(i("INSTANCE_STATUS_STOPPED"), live({}, { app: APP }))).toMatchObject({ state: "instance-stopped" });
    expect(situationOf(i("INSTANCE_STATUS_STARTING"), base, "working")).toMatchObject({ state: "instance-starting", step: "working" });
    expect(situationOf(i("INSTANCE_STATUS_REBUILDING"), live(), "working")).toMatchObject({ state: "instance-starting", rebuilding: true });
    expect(situationOf(i("INSTANCE_STATUS_FAILED"), base)).toMatchObject({ state: "instance-unavailable", word: "failed" });
  });

  it("explains connection, missing RPC and helper failures separately", () => {
    expect(situationOf(i(), live({}, { lost: 5 }))).toEqual({ state: "disconnected" });
    expect(situationOf(i(), live({}, { unsupported: true }))).toEqual({ state: "unsupported" });
    expect(situationOf(i(), base)).toMatchObject({ state: "helper-starting" });
    expect(situationOf(i(), live({ helper: "failed", detail: "out of space" }))).toEqual({ state: "helper-failed", error: "out of space" });
    expect(situationOf(i(), live({ helper: "failed" }, { app: APP }))).toBeUndefined();
    expect(situationOf(i(), live({}, { app: APP, lost: 5 }))).toBeUndefined();
  });

  it("distinguishes empty, denied and unreachable sources", () => {
    const clusters = [{ name: "mini", context: "test", state: "off" as const }];
    expect(situationOf(i(), live({ engine: "none" }))).toEqual({ state: "no-engine", instance: "box" });
    expect(situationOf(i(), live({ engine: "denied", user: "me" }))).toMatchObject({ state: "denied", user: "me" });
    expect(situationOf(i(), live({ clusters }))).toMatchObject({ state: "cluster-off", cluster: "mini" });
    expect(situationOf(i(), live())).toMatchObject({ state: "nothing-running", files: [] });
    const files = [{ path: "compose.yaml", services: ["worker"], canStart: true }];
    expect(situationOf(i(), live({ files }))).toMatchObject({ state: "nothing-running", files, before: false });
    const sources = live({ clusters, engine: "shared", otherContainers: 3, finishedContainers: 1 }).sources;
    expect(notices(APP, sources).map((n) => n.id)).toEqual(["cluster-test", "shared", "finished"]);
  });
});
