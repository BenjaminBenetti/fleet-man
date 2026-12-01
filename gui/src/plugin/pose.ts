// How a pane is shown while a picture is taken of it.
import type { CSSProperties } from "react";
import { create } from "zustand";
import { findTheme, resolved } from "../theme/current";
import { cssOf } from "../theme/resolve";
import type { ThemeSpec } from "../theme/types";
import { ui } from "../store/ui";

export interface Pose {
  theme?: ThemeSpec;
  width?: number;
  height?: number;
}

/** By panel. */
export const usePose = create<Record<string, Pose>>(() => ({}));

export function setPose(panel: string, pose: Pose | undefined): void {
  usePose.setState((s) => {
    const { [panel]: _, ...rest } = s;
    return pose ? { ...rest, [panel]: pose } : rest;
  }, true);
}

/** The theme of an id, or the light or dark one that the user picked. */
export function themeNamed(name: string): ThemeSpec {
  const { lightTheme, darkTheme } = ui().prefs;
  const t = findTheme(name === "light" ? lightTheme : name === "dark" ? darkTheme : name);
  if (!t) throw new Error(`no theme "${name}": give "light", "dark" or the id of one`);
  return t;
}

export function poseStyle({ theme, width, height }: Pose): CSSProperties {
  return {
    ...(theme ? { ...cssOf(resolved(theme)), colorScheme: theme.dark ? "dark" : "light", background: "var(--bg)", color: "var(--text)" } : {}),
    ...(width ? { width, maxWidth: "100%" } : {}),
    ...(height ? { height, maxHeight: "100%" } : {}),
  } as CSSProperties;
}
