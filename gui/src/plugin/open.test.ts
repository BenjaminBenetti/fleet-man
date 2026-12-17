import { beforeEach, expect, it, vi } from "vitest";
import type { MenuItem } from "../ui/overlay";
import { paneCommands, paneItems } from "./open";

const { panel, off, list } = vi.hoisted(() => {
  const pane = (id: string, title: string, of = "app") => ({ id, title, of, place: "main", export: "default" });
  return {
    panel: vi.fn(),
    off: new Set<string>(),
    list: [
      { id: "alpha", name: "Alpha", panes: [pane("a", "A")] },
      { id: "nx", name: "NX", submenu: true, panes: [pane("reviews", "Reviews"), pane("log", "Log", "instance"), pane("sprint", "Sprint")] },
      { id: "zed", name: "Zed", panes: [pane("y", "Y"), pane("z", "Z")] },
    ],
  };
});
vi.mock("../dock/dock", () => ({ openPanel: panel }));
vi.mock("../store/data", () => ({ data: () => ({}), instanceIn: () => undefined }));
vi.mock("../store/ui", () => ({ ui: () => ({}), selectedRef: () => undefined }));
vi.mock("./icon", () => ({ Icon: () => null }));
vi.mock("./store", () => {
  const pluginInfo = (id: string) => list.find((p) => p.id === id);
  return {
    plugins: () => ({ list }),
    pluginInfo,
    pluginIsOn: (id: string) => !off.has(id),
    paneSpec: (id: string, pane: string) => pluginInfo(id)?.panes.find((p) => p.id === pane),
  };
});

const labels = (it: MenuItem) => (it.items ? [it.label, it.items.map((x) => x.label)] : it.label);
beforeEach(() => { vi.clearAllMocks(); off.clear(); });

it("puts a plugin's panes under its name, where they were", () => {
  expect(paneItems("app").map(labels)).toEqual(["A", ["NX", ["Reviews", "Sprint"]], "Y", "Z"]);
});

it("lists the only pane of a menu directly", () => {
  expect(paneItems("instance", { fleet: "f", instance: "i" }).map(labels)).toEqual(["Log"]);
});

it("leaves out a plugin that is off", () => {
  off.add("nx");
  expect(paneItems("app").map(labels)).toEqual(["A", "Y", "Z"]);
});

it("opens a pane of a submenu where the menu was opened", () => {
  paneItems("app", { into: "left" })[1]!.items![1]!.run!();
  expect(panel).toHaveBeenCalledExactlyOnceWith("plugin", expect.objectContaining({ plugin: "nx", pane: "sprint" }), "Sprint", expect.objectContaining({ into: "left" }));
});

it("keeps every pane in the palette by its own title", () => {
  expect(paneCommands().map((c) => c.title)).toEqual(["A", "Reviews", "Sprint", "Y", "Z"]);
});
