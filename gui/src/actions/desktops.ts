import { BridgeError, rpc } from "../api/client";
import type { DesktopSession, ListDesktopEnvironmentsReply } from "../api/proto.gen";
import { findPanel, openPanel, requestClose, type OpenOptions } from "../dock/dock";
import { desktopNameProblem } from "../lib/desktops";
import { refKey, type Ref } from "../lib/instance";
import { data } from "../store/data";
import { attempt, notify } from "../store/ui";
import { confirm, prompt } from "../ui/overlay";

// The daemon allows 30s for an in-instance probe, rename or shutdown.
// The default bridge deadline is only 5s.
const options = { timeoutMs: 60_000 };

export function desktopsOf(r: Ref): DesktopSession[] {
  return data().runtime[refKey(r)]?.desktops ?? [];
}

export async function listDesktopEnvironments(r: Ref): Promise<ListDesktopEnvironmentsReply> {
  try {
    return await rpc("ListDesktopEnvironments", { fleet: r.fleet, instance: r.instance }, options);
  } catch (e) {
    if (e instanceof BridgeError && e.code === "Unimplemented") throw new Error("Update the Fleet daemon to use desktop sessions.");
    throw e;
  }
}

const params = (r: Ref, d: DesktopSession) => ({ fleet: r.fleet, instance: r.instance, desktop: d.id });

/** Attaching never allocates a new desktop or starts a package install. */
export function openDesktop(r: Ref, d: DesktopSession, at?: OpenOptions): void {
  openPanel("desktop", params(r, d), `${d.name} · ${r.instance}`, at);
}

export function desktopPanel(r: Ref, d: DesktopSession) {
  return findPanel("desktop", params(r, d));
}

export async function renameDesktop(r: Ref, d: DesktopSession): Promise<void> {
  const gen = data().conn?.gen;
  await prompt({
    title: "Rename desktop",
    label: "Name",
    value: d.name,
    submit: "Rename",
    maxLength: 128, // 64 Unicode code points can take up to 128 UTF-16 units.
    validate: (v) => desktopNameProblem(v, desktopsOf(r), d.id),
    run: async (name) => {
      if (name === d.name) return;
      if (data().conn?.gen !== gen) throw new Error("That connection is gone");
      await rpc("RenameDesktop", { fleet: r.fleet, instance: r.instance, id: d.id, name }, options);
      if (data().conn?.gen === gen) notify("success", `Renamed desktop ${d.name} → ${name}`);
    },
  });
}

export async function deleteDesktop(r: Ref, d: DesktopSession): Promise<void> {
  const gen = data().conn?.gen;
  if (!(await confirm({
    title: "Delete desktop",
    body: `End ${d.name} on ${refKey(r)}? This closes its apps and removes the temporary desktop profile, including app data stored there. Save your work to the workspace first.`,
    confirm: "Delete",
    danger: true,
  })) || gen !== data().conn?.gen) return;
  await attempt(async () => {
    await rpc("StopDesktop", { fleet: r.fleet, instance: r.instance, id: d.id }, options);
    if (data().conn?.gen !== gen) return;
    const p = desktopPanel(r, d);
    if (p) await requestClose(p.id);
    notify("success", `Deleted desktop ${d.name}`);
  }, "Could not delete desktop. ");
}
