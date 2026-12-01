// Opens plugins' panes.
import { createElement } from "react";
import type { Command } from "../commands";
import { openPanel, type OpenOptions } from "../dock/dock";
import { data, instanceIn } from "../store/data";
import { selectedRef, ui } from "../store/ui";
import type { MenuItem } from "../ui/overlay";
import type { Subject } from "../dock/active";
import { Icon } from "./icon";
import { paneSpec, pluginInfo, pluginIsOn, plugins, type PaneSpec, type PluginInfo } from "./store";

/** Opens a pane, of the active fleet or instance when it is of one and none is
 * given. It throws when there is no such pane. */
export function openPane(plugin: string, pane?: string, opts: OpenOptions & Partial<Subject> = {}) {
  const info = pluginInfo(plugin);
  if (!info) throw new Error(`no plugin "${plugin}"`);
  if (!pluginIsOn(plugin)) throw new Error(`${info.name} is turned off`);
  const spec = pane ? paneSpec(plugin, pane) : info.panes[0];
  if (!spec) throw new Error(`${info.name} has no pane "${pane}"`);
  const { fleet = ui().selection?.fleet, instance = fleet && fleet !== ui().selection?.fleet ? undefined : selectedRef(ui().selection)?.instance, ...o } = opts;
  if (spec.of !== "app" && !fleet) throw new Error(`"${spec.title}" is a pane of a fleet: select one`);
  if (spec.of === "instance" && !instance) throw new Error(`"${spec.title}" is a pane of an instance: select one`);
  if (spec.of !== "app" && !data().state?.fleets[fleet!]) throw new Error(`no fleet "${fleet}"`);
  if (spec.of === "instance" && !instanceIn(data().state, { fleet: fleet!, instance: instance! })) throw new Error(`no instance "${fleet}/${instance}"`);
  const subject = spec.of === "app" ? {} : spec.of === "fleet" ? { fleet } : { fleet, instance };
  const title = spec.of === "app" ? spec.title : `${spec.title} · ${spec.of === "fleet" ? fleet : instance}`;
  const place = spec.place === "main" ? undefined : spec.place;
  return openPanel("plugin", { plugin, pane: spec.id, ...subject, place }, title, { keep: spec.keep, ...(spec.width || spec.height ? { size: { width: spec.width, height: spec.height } } : {}), ...o });
}

/** The panes there are, of plugins that are on. */
function panes(of: PaneSpec["of"]): { info: PluginInfo; spec: PaneSpec }[] {
  return plugins().list.filter((p) => pluginIsOn(p.id)).flatMap((info) => info.panes.filter((x) => x.of === of).map((spec) => ({ info, spec })));
}

const icon = (spec: PaneSpec) => createElement(Icon, { name: spec.icon });

/** The panes of a fleet or an instance, for its menu. */
export function paneItems(of: "fleet" | "instance", s: Subject): MenuItem[] {
  return panes(of).map(({ info, spec }) => ({ label: spec.title, icon: icon(spec), run: () => void openPane(info.id, spec.id, s) }));
}

/** The panes of the window, for the palette and the + of tab bars. */
export function paneCommands(): Command[] {
  return panes("app").map(({ info, spec }) => {
    const open = (at?: OpenOptions) => void openPane(info.id, spec.id, at);
    return { id: `plugin.${info.id}.${spec.id}`, title: spec.title, group: "Plugins", icon: icon(spec), words: `${info.name} ${info.id} ${spec.description ?? ""} pane plugin`, panel: open, run: () => open() };
  });
}
