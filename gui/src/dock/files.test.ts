import type { DockviewApi } from "dockview-react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { openPanel, setDockApi } from "./dock";
import { openFilePreview } from "./open";

vi.mock("../store/data", () => ({}));
vi.mock("../store/ui", () => ({}));
vi.mock("./active", () => ({ intend: vi.fn() }));

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("window", { addEventListener: vi.fn() });
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function group(width: number, ...ids: string[]) {
  return {
    id: ids.join("/"),
    panels: ids.map((id) => ({ id })),
    activePanel: { id: ids.at(-1) },
    api: { location: { type: "grid" }, width, setSize: vi.fn() },
  };
}

function layout(browser: ReturnType<typeof group>, ...others: ReturnType<typeof group>[]) {
  const addPanel = vi.fn();
  setDockApi({
    groups: [browser, ...others],
    activeGroup: browser,
    getPanel: (id: string) => id === "files" ? { group: browser } : undefined,
    addPanel,
    onDidActiveGroupChange: vi.fn(), onDidAddGroup: vi.fn(), onDidRemoveGroup: vi.fn(), onDidLayoutFromJSON: vi.fn(),
  } as unknown as DockviewApi);
  return addPanel;
}

it("opens a single preview in the main grid, away from the compact browser and other windows", () => {
  const popped = group(900, "logs");
  popped.api.location.type = "popout";
  const center = group(800, "dashboard");
  const add = layout(group(296, "explorer", "files"), popped, center, group(316, "inspector"));
  openFilePreview();
  expect(add).toHaveBeenCalledWith(expect.objectContaining({
    id: "filePreview", params: {}, position: { referenceGroup: center, direction: "within" },
  }));
});

it("never covers a browser docked in a custom group with its own preview", () => {
  const center = group(700, "dashboard");
  const add = layout(group(240, "settings", "files"), center);
  openFilePreview();
  expect(add.mock.calls[0]?.[0].position.referenceGroup).toBe(center);
});

it("creates a new main group and preserves the sidebar if all main tabs are closed", () => {
  const browser = group(214, "files");
  const add = layout(browser, group(320, "inspector"));
  openFilePreview();
  expect(add.mock.calls[0]?.[0].position).toEqual({ referenceGroup: browser, direction: "right" });
  expect(browser.api.setSize).toHaveBeenCalledWith({ width: 214 });
});

it.each(["files", "application"])("keeps normal panels off a narrow %s sidebar, but allows them in a wide group", (kind) => {
  const center = group(800, "dashboard");
  for (const width of [296, 640]) {
    const browser = group(width, kind);
    const add = layout(browser, center);
    openPanel("settings", {}, "Settings");
    expect(add.mock.calls[0]?.[0].position.referenceGroup).toBe(width === 296 ? center : browser);
  }
});
