// Moving the focus between panels.
import { openExplorer } from "./open";
import { dockApi, findPanel, requestClose } from "./dock";
import { ui } from "../store/ui";
import { intend } from "./active";

export function closeActivePanel(): void {
  const id = ui().activePanel;
  if (id) void requestClose(id);
}

export function focusTree(): void {
  const p = findPanel("explorer", {}) ?? openExplorer();
  if (p) intend(p.id);
  p?.api.setActive();
  setTimeout(() => p?.view.content.element.querySelector<HTMLElement>("[data-keys=tree]")?.focus(), 30);
}

/** The next or previous tab of the active group. */
export function stepTab(step: 1 | -1): void {
  const g = dockApi()?.activeGroup;
  if (!g || g.panels.length < 2) return;
  const at = g.panels.findIndex((p) => p.id === g.activePanel?.id);
  const next = g.panels[(at + step + g.panels.length) % g.panels.length];
  if (!next) return;
  intend(next.id);
  next.api.setActive();
}
