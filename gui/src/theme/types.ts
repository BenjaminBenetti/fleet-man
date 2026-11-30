/** The 16 ANSI colours, in order: black..white, then bright black..white. */
export type Ansi = readonly [
  string, string, string, string, string, string, string, string,
  string, string, string, string, string, string, string, string,
];

/**
 * A theme, as it is authored: the handful of colours a palette is known by.
 * Everything else (hover tints, soft fills, terminal colours) is derived from
 * these in `resolve.ts`, so a custom theme only needs this much.
 */
export interface ThemeSpec {
  id: string;
  name: string;
  /** One line shown under the preview ("Cool gray & muted green"). */
  description: string;
  family: string;
  dark: boolean;

  /** App canvas: what panels and terminals sit on. */
  bg: string;
  /** Sidebar / chrome: one step away from the canvas. */
  panel: string;
  /** Cards and inputs. */
  card: string;
  border: string;
  fg: string;
  muted: string;
  accent: string;
  /** Text on an accent fill. Picked by contrast when left out. */
  accentFg?: string;

  red: string;
  orange: string;
  yellow: string;
  green: string;
  cyan: string;
  blue: string;
  purple: string;
  pink: string;

  /** Terminal overrides; derived from the palette when left out. */
  ansi?: Ansi;
  termBg?: string;
  termFg?: string;
  cursor?: string;
  selection?: string;

  custom?: boolean;
}

export const COLOR_KEYS = [
  "bg", "panel", "card", "border", "fg", "muted", "accent",
  "red", "orange", "yellow", "green", "cyan", "blue", "purple", "pink",
] as const;
export type ColorKey = (typeof COLOR_KEYS)[number];
