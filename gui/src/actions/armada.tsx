import { Anchor, Check, Plus, RefreshCw, Settings2 } from "lucide-react";
import { bridge, errorText } from "../api/client";
import { guardsPass } from "../dock/dock";
import { openArmada } from "../dock/open";
import { data, type ArmadaEntry } from "../store/data";
import { notify } from "../store/ui";
import type { MenuItem } from "../ui/overlay";

/** Puts the GUI on another daemon of the armada. */
export async function switchTo(e: ArmadaEntry): Promise<void> {
  if (e.current) {
    if (e.status.state === "error") return ping(e, `Retrying ${e.name}…`);
    return notify("info", `Already connected to ${e.name}`);
  }
  if (!(await guardsPass(true))) return;
  try {
    const { message } = await bridge().call<{ message: string }>("armada.switch", { key: e.key });
    if (message) notify("success", message);
  } catch (err) {
    notify("error", errorText(err));
  }
}

export async function ping(e: ArmadaEntry, say = ""): Promise<void> {
  if (say) notify("info", say);
  try {
    const { message } = await bridge().call<{ message: string }>("armada.ping", { key: e.key });
    if (message) notify("success", message);
  } catch (err) {
    notify("error", errorText(err));
  }
}

export function armadaMenu(): MenuItem[] {
  void bridge().call("armada.pingAll").catch(() => undefined);
  const { entries } = data().armada;
  return [
    { heading: "Armada" },
    ...entries.map((e) => ({
      label: e.name,
      icon: e.current ? <Check size={14} /> : <Anchor size={14} />,
      hint: [e.badge, statusWord(e)].filter(Boolean).join(" "),
      run: () => void switchTo(e),
    })),
    { separator: true },
    { label: "Add a remote fleet…", icon: <Plus size={14} />, run: () => openArmada() },
    { label: "Reconnect", icon: <RefreshCw size={14} />, run: () => void bridge().call("daemon.reconnect") },
    { label: "Manage the armada", icon: <Settings2 size={14} />, run: () => openArmada() },
  ];
}

export function statusWord(e: ArmadaEntry): string {
  switch (e.status.state) {
    case "connected":
      return "online";
    case "error":
      return "offline";
    case "pinging":
      return "…";
  }
  return "";
}
