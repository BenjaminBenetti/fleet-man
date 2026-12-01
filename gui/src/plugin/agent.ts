// The user's coding agent, at work on plugins.
import { dockApi, kindOf } from "../dock/dock";
import { openLocal } from "../dock/open";
import { data } from "../store/data";
import { notify, selectedRef, ui } from "../store/ui";
import { openPane } from "./open";
import { onNewPlugin, pluginInfo, problemText } from "./store";

const KIND = "plugin-agent";

export const NO_AGENT = "It needs a coding agent on this machine: Claude Code, Codex, Gemini or Copilot";

function start(title: string, arg: { id?: string; problem?: string }): void {
  if (!data().app?.agent) return notify("warning", NO_AGENT);
  openLocal(KIND, title, JSON.stringify(arg));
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

/** Shows a plugin that an agent made as soon as it is there. */
export function startPluginAgent(): void {
  onNewPlugin((p) => {
    const agent = dockApi()?.panels.filter((x) => kindOf(x) === "local" && x.params?.["kind"] === KIND).at(-1);
    const pane = p.panes.find((x) => x.of === "app" || (x.of === "fleet" ? ui().selection : selectedRef(ui().selection)));
    if (!agent || !pane) return notify("success", `Plugin ${p.name} was added`);
    openPane(p.id, pane.id, pane.place === "main" ? { beside: agent.id, direction: "right", inactive: true } : { inactive: true });
  });
}
