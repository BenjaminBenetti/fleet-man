import { beforeEach, expect, it, vi } from "vitest";
import { createPane, editPlugin, fixPlugin, openAgent, pluginPrompt } from "./agent";

const { local, warn, state } = vi.hoisted(() => ({ local: vi.fn(), warn: vi.fn(), state: { agent: "Claude Code" as string | undefined, dir: "/home/sam/.fleet/plugins" } }));
vi.mock("../dock/dock", () => ({ dockApi: () => undefined, kindOf: () => "" }));
vi.mock("../dock/open", () => ({ openLocal: local }));
vi.mock("../store/data", () => ({ data: () => ({ app: { agent: state.agent } }) }));
vi.mock("../store/ui", () => ({ notify: warn, ui: () => ({}), selectedRef: () => undefined }));
vi.mock("./open", () => ({ openPane: vi.fn() }));
vi.mock("./store", () => ({
  onNewPlugin: vi.fn(),
  pluginInfo: (id: string) => (id === "mine" ? { id, name: "Mine" } : undefined),
  plugins: () => ({ dir: state.dir }),
  problemText: () => "",
}));

beforeEach(() => {
  local.mockClear();
  warn.mockClear();
  state.agent = "Claude Code";
  state.dir = "/home/sam/.fleet/plugins";
});

const sent = () => {
  const [kind, title, arg] = local.mock.calls[0]!;
  const { session, agent: _, ...rest } = JSON.parse(arg as string) as { prompt: string; dir: string; agent?: string; session?: string };
  ids.push(session);
  return { kind, title, ...rest };
};
const ids: (string | undefined)[] = [];

it("gives each tab a conversation of its own, of an agent that can resume it", () => {
  ids.length = 0;
  openAgent("One", "Go.");
  sent();
  local.mockClear();
  openAgent("Two", "Go.");
  sent();
  local.mockClear();
  state.agent = "Codex";
  openAgent("Three", "Go.");
  sent();
  expect(ids).toEqual([expect.any(String), expect.any(String), undefined]);
  expect(ids[0]).not.toBe(ids[1]);
});

it("opens the agent with a prompt of the caller's, in the user's home unless a folder is named", () => {
  openAgent("Set up the brief", "Guide me through it.");
  expect(sent()).toEqual({ kind: "agent", title: "Set up the brief", prompt: "Guide me through it.", dir: "" });
  local.mockClear();
  openAgent("Set up the brief", "Guide me through it.", { dir: "/srv/work" });
  expect(sent().dir).toBe("/srv/work");
});

it("says so, and opens nothing, on a machine without an agent", () => {
  state.agent = undefined;
  openAgent("Set up the brief", "Guide me through it.");
  expect(local).not.toHaveBeenCalled();
  expect(warn).toHaveBeenCalledWith("warning", expect.stringContaining("coding agent"));
});

it("work on a plugin is the same call: its own prompt, in the plugins folder", () => {
  createPane();
  expect(sent()).toEqual({ kind: "agent", title: "New pane", prompt: pluginPrompt(state.dir), dir: state.dir });
  local.mockClear();
  editPlugin("mine");
  expect(sent()).toMatchObject({ title: "Edit Mine", prompt: pluginPrompt(state.dir, { id: "mine" }) });
  local.mockClear();
  fixPlugin("mine", "index.tsx:1:1: broken");
  expect(sent()).toMatchObject({ title: "Fix Mine", prompt: pluginPrompt(state.dir, { id: "mine", problem: "index.tsx:1:1: broken" }) });
});

it("the plugin prompts name the guide, the folder and the problem", () => {
  const guide = "/home/sam/.fleet/plugins/.sdk/GUIDE.md";
  expect(pluginPrompt(state.dir)).toBe(
    `I want a new pane in the fleet desktop GUI: a GUI plugin. Read ${guide} in full first, it is the guide to writing one. Then ask me what the pane should show and do, and build it in /home/sam/.fleet/plugins. The GUI is running and loads what you save.`,
  );
  expect(pluginPrompt(state.dir, { id: "mine" })).toBe(
    `This is about the fleet desktop GUI plugin in /home/sam/.fleet/plugins/mine. Read ${guide} in full first, it is the guide to writing one, then the plugin's own files. Then ask me what to change about it. The GUI is running and loads what you save.`,
  );
  expect(pluginPrompt(state.dir, { id: "mine", problem: "index.tsx:1:1: broken" })).toMatch(/It fails with the error below: find the cause and fix it\.\n\nindex\.tsx:1:1: broken$/);
  expect(pluginPrompt("C:\\Users\\sam\\.fleet\\plugins", { id: "mine" })).toContain("C:\\Users\\sam\\.fleet\\plugins\\mine");
});

it("waits for the plugins folder to be known", () => {
  state.dir = "";
  createPane();
  expect(local).not.toHaveBeenCalled();
});
