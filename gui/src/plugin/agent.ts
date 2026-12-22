// The user's coding agent in a terminal, started with a first prompt: the
// app's own for work on plugins, or a plugin's for what it guides the user
// through.
import { dockApi, kindOf } from "../dock/dock";
import { openLocal } from "../dock/open";
import { startOver } from "../lib/agentTab";
import { data } from "../store/data";
import { notify, selectedRef, ui } from "../store/ui";
import { openPane } from "./open";
import { onNewPlugin, pluginInfo, plugins, problemText } from "./store";

const KIND = "agent";

export const NO_AGENT = "It needs a coding agent on this machine: Claude Code, Codex, Gemini or Copilot";

/**
 * Opens the user's coding agent in a terminal, with the Fleet Admiral skill
 * loaded and `prompt` as what the user says first. It works in `dir`, an
 * absolute folder of the app's machine: the user's home unless one is given.
 */
export function openAgent(title: string, prompt: string, opts: { dir?: string } = {}): void {
  const agent = data().app?.agent;
  if (!agent) return notify("warning", NO_AGENT);
  openLocal(KIND, title, startOver(JSON.stringify({ prompt, dir: opts.dir ?? "" }), agent));
}

/** `parts` under `dir`, with the separator `dir` has. */
const under = (dir: string, ...parts: string[]) => [dir, ...parts].join(dir.includes("\\") && !dir.includes("/") ? "\\" : "/");

/** What the agent is told first, for work on plugins: a new pane, or the plugin `id` names, which may have a problem. */
export function pluginPrompt(dir: string, arg: { id?: string; problem?: string } = {}): string {
  const guide = under(dir, ".sdk", "GUIDE.md");
  if (!arg.id)
    return (
      `I want a new pane in the fleet desktop GUI: a GUI plugin. Read ${guide} in full first, it is the guide to writing one. ` +
      `Then ask me what the pane should show and do, and build it in ${dir}. The GUI is running and loads what you save.`
    );
  const about = `This is about the fleet desktop GUI plugin in ${under(dir, arg.id)}. Read ${guide} in full first, it is the guide to writing one, then the plugin's own files. `;
  if (arg.problem) return `${about}It fails with the error below: find the cause and fix it.\n\n${arg.problem}`;
  return `${about}Then ask me what to change about it. The GUI is running and loads what you save.`;
}

/** Starts the agent in the plugins folder. */
function start(title: string, arg: { id?: string; problem?: string }): void {
  const dir = plugins().dir;
  if (!dir) return notify("warning", "The plugins folder is not known yet");
  openAgent(title, pluginPrompt(dir, arg), { dir });
}

/** Has the agent make a new plugin. */
export const createPane = (): void => start("New pane", {});

/** Has it change one. */
export const editPlugin = (id: string): void => start(`Edit ${pluginInfo(id)?.name ?? id}`, { id });

/** Has it fix what is wrong with one. */
export function fixPlugin(id: string, problem?: string): void {
  const p = pluginInfo(id);
  start(`Fix ${p?.name ?? id}`, { id, problem: problem || (p && problemText(p)) || "It does not work." });
}

/** Whether a panel is an agent's that works in the plugins folder. */
function worksOnPlugins(params: Record<string, unknown> | undefined): boolean {
  if (params?.["kind"] !== KIND || typeof params["arg"] !== "string") return false;
  try {
    return (JSON.parse(params["arg"]) as { dir?: string }).dir === plugins().dir;
  } catch {
    return false;
  }
}

/** Shows a plugin that an agent made as soon as it is there. */
export function startPluginAgent(): void {
  onNewPlugin((p) => {
    const agent = dockApi()?.panels.filter((x) => kindOf(x) === "local" && worksOnPlugins(x.params)).at(-1);
    const pane = p.panes.find((x) => x.of === "app" || (x.of === "fleet" ? ui().selection : selectedRef(ui().selection)));
    if (!agent || !pane) return notify("success", `Plugin ${p.name} was added`);
    openPane(p.id, pane.id, pane.place === "main" ? { beside: agent.id, direction: "right", inactive: true } : { inactive: true });
  });
}
