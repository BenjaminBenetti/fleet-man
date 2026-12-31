import { describe, expect, it } from "vitest";
import { plain } from "../../../test/application/samples";
import { APP, SOURCES } from "../../../test/application/shop";
import type { Sources } from "../model";
import { notices } from "./notices";
import { emptied } from "./situation";

const s = (over: Partial<Sources>): Sources => ({ ...SOURCES, ...over });
const titles = (...a: Parameters<typeof notices>) => notices(...a).map((n) => n.title);

describe("notices", () => {
  it("says nothing where nothing is missing", () => expect(notices(APP, SOURCES)).toEqual([]));
  it("says that lines without numbers are only open connections", () => {
    const [n] = notices(plain(), s({ telemetry: "none-seen" }));
    expect([n!.title, n!.action]).toEqual(["No telemetry seen", undefined]);
    expect(n!.text).toContain("open connections only");
  });
  it("tells declared lines and no lines apart from seen ones", () => {
    expect(notices(plain("declared"), s({ telemetry: "none-seen" }))[0]!.text).toContain("No connection has been seen yet");
    expect(notices(plain("none"), s({ telemetry: "none-seen" }))[0]!.text).toContain("A line appears when");
  });
  it("says that fleet stands in and how to stop that, before and after telemetry comes", () => {
    const at = { standIn: "otel-collector:4317" };
    for (const [n] of [notices(plain(), s({ telemetry: "none-seen", ...at }), { waiting: true }), notices(APP, s({ telemetry: "receiving", ...at }))]) {
      expect(n).toMatchObject({ tone: "info", action: { id: "stop-collecting" } });
      expect(n!.text).toContain("to otel-collector:4317, where nothing else listens");
    }
  });
  it("offers to turn it on again only to someone who turned it off", () => {
    expect(notices(plain(), s({ telemetry: "off" }))[0]).toMatchObject({ title: "Telemetry is off", action: { id: "collect" } });
    for (const telemetry of ["none-seen", "nothing-listening", "encrypted", "receiving"] as const) expect(notices(plain(), s({ telemetry }))[0]!.action).toBeUndefined();
  });
  it("names the address where nothing listens and fleet cannot either", () => {
    const [n] = notices(plain(), s({ telemetry: "nothing-listening" }), { to: "otel-collector:4317" });
    expect(n!.text).toContain("send telemetry to otel-collector:4317, where nothing listens");
    expect(notices(plain(), s({ telemetry: "nothing-listening" }))[0]!.text).toContain("send telemetry to an address where nothing listens");
  });
  it("waits in words, also when lines had numbers before", () => expect(titles(APP, SOURCES, { waiting: true })).toEqual(["Listening for telemetry"]));
  it("puts what makes the map wrong before what makes it poor", () => expect(titles(plain(), { engine: "denied", helper: "failed", clusters: [{ name: "minikube", context: "mini", state: "off" }], telemetry: "none-seen" })).toEqual(["Fleet's helper has stopped", "No permission to use Docker", "The cluster minikube is off"]));
  it("does not let one hide that the helper has stopped", () => expect(notices(APP, s({ helper: "failed" })).map((n) => n.stays)).toEqual([true]));
  it("does not speak of lines to a single container", () => expect(notices({ groups: [], edges: [], nodes: APP.nodes.slice(0, 1) }, s({ telemetry: "none-seen" }))).toEqual([]));
  it("gives another case another id, so hiding one does not hide the next", () => {
    const ids = (["none-seen", "nothing-listening", "encrypted", "receiving", "off"] as const).map((telemetry) => notices(plain(), s({ telemetry }))[0]!.id);
    expect(new Set(ids).size).toBe(5);
  });
});

describe("when the last container goes", () => {
  it("claims only what the sources prove", () => {
    expect(emptied(s({ engine: "none", clusters: undefined }))).toMatchObject({ ready: { docker: false, cluster: undefined }, before: true });
    expect(emptied(s({ engine: "own", clusters: [{ name: "minikube", context: "mini", state: "on" }] }), [{ path: "compose.yaml", services: ["api"] }])).toMatchObject({ files: [{ path: "compose.yaml" }], ready: { docker: true, cluster: "minikube" } });
  });
});
