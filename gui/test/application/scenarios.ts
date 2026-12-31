// The instances of the prototype. Each is a case the panel has to deal with.
import type { InstanceChoice } from "../../src/application/panel/InstancePicker";
import type { App, Sources } from "../../src/application/model";
import { arrive, begin, collect, goThrough, lookAgain, reconnect, startCluster, type Life, type Start } from "./life";
import { dense, flat60, groups } from "./samples";
import { APP, NOW, ONE, SITUATIONS, SOCKETS_ONLY, SOURCES } from "./shop";

export interface Scenario { key: string; /** In the bar of the prototype. */ title: string; start: Start; }

const only = (app: App, keep: (group: string | undefined) => boolean): App => {
  const nodes = app.nodes.filter((n) => keep(n.group)), ids = new Set(nodes.map((n) => n.id));
  return { groups: app.groups.filter((g) => keep(g.id)), nodes, edges: app.edges.filter((e) => ids.has(e.from) && ids.has(e.to)) };
};
const without = (app: App, id: string): App => ({ ...app, nodes: app.nodes.filter((n) => n.id !== id), edges: app.edges.filter((e) => e.from !== id && e.to !== id) });
const FIRST = without(SOCKETS_ONLY, "platform/otel-collector"), TO = "otel-collector:4317";
const quiet: Sources = { engine: "own", telemetry: "none-seen", helper: "ready" }, plain: Sources = { ...quiet, telemetry: "receiving" };

export const SCENARIOS: Scenario[] = [
  { key: "storefront/checkout-fix", title: "The shop", start: { app: APP, sources: SOURCES, shop: true } },
  { key: "storefront/new-cart", title: "First look, no collector", start: { app: FIRST, sources: { ...SOURCES, telemetry: "none-seen", standIn: TO }, waiting: true, due: [{ at: 1, run: collect }], shop: true, hidden: without(APP, "platform/otel-collector"), to: TO } },
  { key: "storefront/docs-update", title: "Nothing running", start: { sources: quiet, situation: SITUATIONS.nothingRunning, shop: true } },
  { key: "storefront/search-tuning", title: "Stopped instance", start: { sources: SOURCES, situation: { state: "instance-stopped", instance: "search-tuning" }, shop: true } },
  { key: "tools/cli-release", title: "No Docker", start: { sources: { ...quiet, engine: "none" }, situation: { state: "no-engine", instance: "cli-release" } } },
  { key: "tools/ci-image", title: "Docker not permitted", start: { sources: { ...quiet, engine: "denied" }, situation: SITUATIONS.denied } },
  { key: "platform/monorepo", title: "60 containers in one group", start: { app: flat60(), sources: { ...quiet, clusters: [{ name: "minikube", context: "minikube", state: "on" }] } } },
  { key: "platform/all-teams", title: "6 groups of 10", start: { app: groups(6), sources: { ...quiet, clusters: [{ name: "minikube", context: "minikube", state: "on" }] } } },
  { key: "platform/event-bus", title: "Busy lines", start: { app: dense(), sources: plain } },
  { key: "blog/theme", title: "One container", start: { app: ONE, sources: quiet } },
  { key: "storefront/hotfix", title: "Getting ready", start: { sources: SOURCES, situation: { state: "helper-starting", step: "copying the helper into the instance" }, shop: true, due: [{ at: 8, run: (l) => ({ ...begin({ app: APP, sources: SOURCES, shop: true }), tick: l.tick, now: l.now }) }] } },
  { key: "tools/old-box", title: "Helper failed", start: { sources: { ...quiet, helper: "failed" }, situation: SITUATIONS.helperFailed } },
  { key: "storefront/cluster-off", title: "Cluster off", start: { app: only(APP, (g) => g !== "search"), sources: { ...SOURCES, clusters: [{ name: "minikube", context: "minikube", state: "off" }] }, shop: true } },
  { key: "platform/remote-box", title: "Connection lost", start: { app: APP, sources: SOURCES, shop: true, lost: NOW } },
];
export const scenario = (key: string): Scenario => SCENARIOS.find((s) => s.key === key) ?? SCENARIOS[0]!;

/** How an instance is shown in the list of all. */
export function choice(key: string, l: Life): InstanceChoice {
  const [fleet, name] = key.split("/") as [string, string], s = l.situation?.state;
  return { key, fleet, name, ...(l.lost ? { state: "unknown", word: "not connected" } : s === "instance-stopped" ? { state: "stopped" } : s === "instance-starting" ? { state: "starting" } : { state: "running" }) };
}

/** What the buttons of an empty panel do in each. */
export const general = (key: string) => {
  const name = key.split("/")[1] ?? key;
  return {
    startInstance: goThrough([{ state: "instance-starting", instance: name, step: "starting the container" }, { state: "instance-starting", instance: name, step: "running postStartCommand" }, { state: "helper-starting", step: "looking for containers" }], arrive(APP)),
    startFile: (path: string) => (l: Life): Life => {
      const group = APP.groups.find((g) => g.where === path)?.id ?? "storefront";
      const up = arrive(only(FIRST, (g) => g === group))({ ...l, sources: { ...l.sources, telemetry: "none-seen" }, hidden: only(without(APP, "platform/otel-collector"), (g) => g === group), traces: [] });
      return group === "platform" ? up : collect({ ...up, to: TO });
    },
    again: (l: Life): Life => (l.situation?.state === "helper-failed" ? goThrough([{ state: "helper-starting", step: "copying the helper into the instance" }], (x) => ({ ...x, situation: { state: "nothing-running", files: [] } }), 4)(l) : lookAgain(l)),
    startCluster, reconnect,
    retryHelper: lookAgain,
  };
};
