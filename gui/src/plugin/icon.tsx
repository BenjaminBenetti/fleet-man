// Icons that plugins name.
import { icons, Puzzle, type LucideIcon } from "lucide-react";
import { usePlugins } from "./store";

/** The Lucide icon of a name such as "git-branch". */
export function iconNamed(name: string | undefined): LucideIcon {
  const key = (name ?? "").replace(/(^|[-_ ])([a-z0-9])/g, (_m, _s, c: string) => c.toUpperCase());
  return (icons as Record<string, LucideIcon>)[key] ?? Puzzle;
}

export function Icon({ name, size = 14, color }: { name?: string; size?: number; color?: string }) {
  const I = iconNamed(name);
  return <I size={size} style={{ color }} />;
}

export function PaneIcon({ plugin, pane, size, color }: { plugin: string; pane: string; size?: number; color?: string }) {
  const name = usePlugins((s) => s.list.find((p) => p.id === plugin)?.panes.find((p) => p.id === pane)?.icon);
  return <Icon name={name} size={size} color={color} />;
}
