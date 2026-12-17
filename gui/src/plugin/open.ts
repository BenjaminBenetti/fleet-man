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

/** The plugins that are on, each with its panes of a kind. */
function panes(of: PaneSpec["of"]): { info: PluginInfo; specs: PaneSpec[] }[] {
  return plugins().list.filter((p) => pluginIsOn(p.id)).map((info) => ({ info, specs: info.panes.filter((x) => x.of === of) }));
}

const icon = (name: string | undefined) => createElement(Icon, { name });

/** The panes of the window, a fleet or an instance, for a menu. Those of a
 * plugin that asks for it are in a submenu, unless there is only one. */
export function paneItems(of: PaneSpec["of"], opts: OpenOptions & Partial<Subject> = {}): MenuItem[] {
  return panes(of).flatMap(({ info, specs }): MenuItem[] => {
    const items = specs.map((spec) => ({ label: spec.title, icon: icon(spec.icon), run: () => void openPane(info.id, spec.id, opts) }));
    return info.submenu && items.length > 1 ? [{ label: info.name, icon: icon(info.icon), items }] : items;
  });
}

/** The panes of the window, for the palette. */
export function paneCommands(): Command[] {
  return panes("app").flatMap(({ info, specs }) =>
    specs.map((spec) => ({ id: `plugin.${info.id}.${spec.id}`, title: spec.title, group: "Plugins", icon: icon(spec.icon), words: `${info.name} ${info.id} ${spec.description ?? ""} pane plugin`, run: () => void openPane(info.id, spec.id) })),
  );
}
