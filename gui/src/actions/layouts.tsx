// Saved window layouts: arrangements of the dock's panels to switch between.
import { deleteLayout, saveLayout } from "../dock/dock";
import { data } from "../store/data";
import { notify, setPrefs, ui } from "../store/ui";
import { choose, confirm, prompt } from "../ui/overlay";

const named = (name: string) => ui().prefs.layouts.find((l) => l.name === name);

/** The saved layout in use, if it is still there. */
export function currentLayout(): string {
  const { layout } = ui().prefs;
  return layout && named(layout) ? layout : "";
}

/** Saves the panels open now under a name it asks for, asking before it
 * replaces a layout. */
export async function saveLayoutAs(): Promise<void> {
  const name = await prompt({ title: "Save layout", label: "Name", placeholder: "my layout", hint: "The panels open now, where they are: popped out windows too.", submit: "Save" });
  if (!name) return;
  if (named(name) && !(await confirm({ title: "Replace layout", body: `There is a layout named ${name}. Replace it with the panels open now?`, confirm: "Replace", danger: true }))) return;
  saveLayout(name);
}

/** Replaces a layout with the panels open now. */
export async function updateLayout(name: string): Promise<void> {
  if (!named(name) || !(await confirm({ title: `Update ${name}`, body: `Replace the layout ${name} with the panels open now?`, confirm: "Update" }))) return;
  saveLayout(name);
}

export async function renameLayout(name: string): Promise<void> {
  const to = await prompt({
    title: "Rename layout",
    label: "Name",
    value: name,
    submit: "Rename",
    validate: (v) => (v !== name && named(v) ? `There is a layout named ${v}` : ""),
  });
  if (!to || to === name) return;
  const { layouts, layout } = ui().prefs;
  setPrefs({ layouts: layouts.map((l) => (l.name === name ? { ...l, name: to } : l)), layout: layout === name ? to : layout });
}

export async function removeLayout(name: string): Promise<void> {
  if (!(await confirm({ title: "Delete layout", body: `Delete the layout ${name}? The panels open now stay where they are.`, confirm: "Delete", danger: true }))) return;
  deleteLayout(name);
  notify("success", `Deleted layout ${name}`);
}

/** Moves a layout up or down the list, which menus show it in. */
export function moveLayout(name: string, step: -1 | 1): void {
  const list = [...ui().prefs.layouts];
  const at = list.findIndex((l) => l.name === name);
  const to = at + step;
  if (at < 0 || to < 0 || to >= list.length) return;
  [list[at], list[to]] = [list[to]!, list[at]!];
  setPrefs({ layouts: list });
}

/** Asks which layout, then does it. */
export async function pickLayout(title: string, then: (name: string) => unknown): Promise<void> {
  const name = await choose({ title, items: ui().prefs.layouts.map((l) => ({ value: l.name, label: l.name })) });
  if (name) await then(name);
}

/** The daemon a layout was saved on, by the name the user knows it by. */
export function daemonName(key: string | undefined): string {
  if (!key) return "this machine's daemon";
  return data().armada.entries.find((e) => e.key === key)?.name ?? key;
}
