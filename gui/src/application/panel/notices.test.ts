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
    for (const [n] of [notices(plain(), s({ telemetry: "none-seen", ...at, waiting: true })), notices(APP, s({ telemetry: "receiving", ...at }))]) {
      expect(n).toMatchObject({ tone: "info", action: { id: "stop-collecting" } });
      expect(n!.text).toContain("to otel-collector:4317, where nothing else listens");
    }
  });
  it("offers to turn it on again only to someone who turned it off", () => {
    expect(notices(plain(), s({ telemetry: "off" }))[0]).toMatchObject({ title: "Telemetry is off", action: { id: "collect" } });
    for (const telemetry of ["none-seen", "nothing-listening", "encrypted", "receiving"] as const) expect(notices(plain(), s({ telemetry }))[0]!.action).toBeUndefined();
  });
  it("names the address where nothing listens and fleet cannot either", () => {
    const [n] = notices(plain(), s({ telemetry: "nothing-listening", unservedTarget: "otel-collector:4317" }));
    expect(n!.text).toContain("send telemetry to otel-collector:4317, where nothing listens");
    expect(notices(plain(), s({ telemetry: "nothing-listening" }))[0]!.text).toContain("send telemetry to an address where nothing listens");
  });
  it("does not announce a first listen again after the receiver actually got data", () => {
    const receiver = s({ standIn: "otel:4317", telemetry: "none-seen" });
    expect(titles(APP, { ...receiver, waiting: true })).toEqual(["Fleet is listening for telemetry"]);
    expect(titles(APP, { ...receiver, waiting: false })).toEqual(["Fleet is collecting telemetry"]);
    expect(titles(APP, { ...SOURCES, waiting: true })).toEqual(["Listening for telemetry"]);
  });
  it("puts what makes the map wrong before what makes it poor", () => expect(titles(plain(), { engine: "denied", helper: "failed", clusters: [{ name: "minikube", context: "mini", state: "off" }], telemetry: "none-seen" })).toEqual(["Fleet's helper has stopped", "No permission to use Docker", "The cluster minikube is off"]));
  it("does not let one hide that the helper has stopped", () => expect(notices(APP, s({ helper: "failed" })).map((n) => n.stays)).toEqual([true]));
  it("does not speak of lines to a single container", () => expect(notices({ groups: [], edges: [], nodes: APP.nodes.slice(0, 1) }, s({ telemetry: "none-seen" }))).toEqual([]));
  it("keeps the receiver disclosure and on/off choice even for a single service", () => {
    const app = { ...APP, nodes: APP.nodes.slice(0, 1), edges: [] };
    expect(notices(app, s({ telemetry: "off" }))[0]).toMatchObject({ action: { label: "Turn on" } });
    const [n] = notices(app, s({ telemetry: "none-seen", standIn: "otel:4317" }));
    expect(n).toMatchObject({ title: "Fleet is listening for telemetry", waiting: true, action: { label: "Turn off" } });
    expect(n!.text).toContain("Nothing has come yet");
  });
  it("does not mistake a one-service trace for logs alone", () => {
    expect(titles(plain(), s({ telemetry: "receiving", hasTraces: true }))).toEqual([]);
    expect(titles(plain(), s({ telemetry: "receiving" }), { hasTraces: false })).toEqual(["No traces yet"]);
  });
  it("reports sampling, loss and partial failures while other services are sending data", () => {
    const sampled = s({ telemetry: "receiving", sampled: true });
    const [info] = notices(APP, sampled);
    expect(info!.text).toContain("only the calls Fleet saw");
    const [missed] = notices(APP, { ...sampled, missed: true, telemetryDetail: "Some telemetry is encrypted." });
    expect(missed!.id).not.toBe(info!.id);
    expect(missed!.tone).toBe("warning");
    expect(missed!.text).toMatch(/missed.*sampled.*encrypted/);
    const [limited] = notices(plain(), { ...sampled, missed: true, standIn: "otel:4317" });
    expect(limited!.action?.id).toBe("stop-collecting");
    expect(limited!.text).toMatch(/otel:4317.*missed.*sampled/);
  });
  it("does not claim a collector or show outdated diagnostics when telemetry is unavailable", () => {
    expect(notices(APP, s({ telemetry: undefined, sampled: true, missed: true }))).toEqual([]);
    expect(titles(plain(), s({ telemetry: "off", sampled: true, missed: true }))).toEqual(["Telemetry is off"]);
    expect(notices(plain("declared"), s({ telemetry: "off" }))[0]!.text).not.toContain("No connection has been seen");
    const detail = "A collector handover was interrupted.";
    expect(notices(plain(), s({ telemetry: "off", telemetryDetail: detail }))[0]!.text).toContain(detail);
  });
  it("keeps the stand-in and missed-data notices visible alongside other source problems", () => {
    const clusters = ["a", "b", "c"].map((name) => ({ name, context: name, state: "off" as const }));
    for (const extra of [{ missed: true }, { standIn: "otel:4318" }]) {
      expect(notices(APP, s({ clusters, ...extra }))[0]!.about).toBe("telemetry");
    }
  });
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
