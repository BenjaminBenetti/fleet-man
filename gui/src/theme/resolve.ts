import { alpha, contrast, ensureContrast, mix, readable } from "./color";
import type { Ansi, ThemeSpec } from "./types";

/** Every colour the UI draws with, derived from a ThemeSpec. */
export interface ResolvedTheme {
  spec: ThemeSpec;
  css: Record<string, string>;
  terminal: {
    background: string;
    foreground: string;
    cursor: string;
    cursorAccent: string;
    selectionBackground: string;
    ansi: Ansi;
  };
}

function deriveAnsi(t: ThemeSpec): Ansi {
  const black = t.dark ? mix(t.bg, t.fg, 0.18) : t.fg;
  const white = t.dark ? mix(t.fg, t.bg, 0.12) : mix(t.fg, t.bg, 0.55);
  const brightBlack = t.muted;
  const brightWhite = t.dark ? mix(t.fg, "#ffffff", 0.4) : mix(t.fg, t.bg, 0.2);
  const bright = (c: string) => (t.dark ? mix(c, "#ffffff", 0.18) : mix(c, "#000000", 0.12));
  return [
    black, t.red, t.green, t.yellow, t.blue, t.purple, t.cyan, white,
    brightBlack, bright(t.red), bright(t.green), bright(t.yellow), bright(t.blue), bright(t.pink), bright(t.cyan), brightWhite,
  ];
}

export function resolveTheme(t: ThemeSpec): ResolvedTheme {
  const ink = t.dark ? "#ffffff" : "#000000";
  const accentFg = t.accentFg ?? readable(t.accent, t.bg, t.dark ? "#101113" : "#ffffff", "#101113");
  const soft = (c: string, amount = t.dark ? 0.16 : 0.13) => mix(t.bg, c, amount);
  // Status colours carry text, so they must read on the surfaces they sit on.
  const onCard = (c: string) => ensureContrast(c, t.card, t.dark ? 3.6 : 3.4, ink);
  const termBg = t.termBg ?? t.bg;

  const css: Record<string, string> = {
    bg: t.bg,
    panel: t.panel,
    card: t.card,
    raised: mix(t.card, ink, t.dark ? 0.045 : 0.03),
    hover: mix(t.card, ink, t.dark ? 0.075 : 0.055),
    "hover-soft": alpha(t.fg, 0.055),
    press: alpha(t.fg, 0.1),
    sunken: mix(t.bg, "#000000", t.dark ? 0.16 : 0.035),
    border: t.border,
    "border-soft": mix(t.bg, t.border, 0.62),
    "border-strong": mix(t.border, t.fg, 0.28),
    text: t.fg,
    "text-strong": mix(t.fg, ink, 0.25),
    muted: ensureContrast(t.muted, t.card, 3.2, t.fg),
    faint: mix(t.muted, t.bg, 0.35),
    accent: t.accent,
    "accent-text": ensureContrast(t.accent, t.card, 3.6, ink),
    "accent-hover": mix(t.accent, ink, 0.14),
    "accent-fg": accentFg,
    "accent-soft": soft(t.accent, t.dark ? 0.19 : 0.14),
    "accent-soft-hover": soft(t.accent, t.dark ? 0.26 : 0.2),
    "accent-border": mix(t.border, t.accent, 0.6),
    success: onCard(t.green),
    warning: onCard(t.yellow),
    danger: onCard(t.red),
    info: onCard(t.cyan),
    ship: onCard(t.blue),
    merged: onCard(t.purple),
    "success-soft": soft(t.green),
    "warning-soft": soft(t.yellow),
    "danger-soft": soft(t.red),
    "info-soft": soft(t.cyan),
    "ship-soft": soft(t.blue),
    "merged-soft": soft(t.purple),
    "danger-fg": readable(t.red, "#ffffff", "#141414"),
    overlay: t.dark ? "rgba(0, 0, 0, 0.42)" : alpha(mix(t.fg, "#000000", 0.3), 0.28),
    shadow: t.dark ? "rgba(0, 0, 0, 0.42)" : alpha(mix(t.fg, "#000000", 0.3), 0.16),
    "c-red": onCard(t.red), "c-orange": onCard(t.orange), "c-yellow": onCard(t.yellow), "c-green": onCard(t.green),
    "c-cyan": onCard(t.cyan), "c-blue": onCard(t.blue), "c-purple": onCard(t.purple), "c-pink": onCard(t.pink),
    "term-bg": termBg,
  };

  return {
    spec: t,
    css,
    terminal: {
      background: termBg,
      foreground: t.termFg ?? (contrast(t.fg, termBg) < 4 ? ensureContrast(t.fg, termBg, 4.5, ink) : t.fg),
      cursor: t.cursor ?? t.accent,
      cursorAccent: termBg,
      selectionBackground: t.selection ?? alpha(t.accent, t.dark ? 0.3 : 0.24),
      ansi: t.ansi ?? deriveAnsi(t),
    },
  };
}

/** Writes a theme's variables onto a document (the main window or a pop-out). */
/** The variables that style sheets take colors from. */
export const cssOf = (theme: ResolvedTheme): Record<string, string> => Object.fromEntries(Object.entries(theme.css).map(([k, v]) => [`--${k}`, v]));

export function applyTheme(theme: ResolvedTheme, doc: Document): void {
  const root = doc.documentElement;
  for (const [k, v] of Object.entries(cssOf(theme))) root.style.setProperty(k, v);
  root.style.colorScheme = theme.spec.dark ? "dark" : "light";
  root.dataset["theme"] = theme.spec.id;
  root.dataset["mode"] = theme.spec.dark ? "dark" : "light";
}
