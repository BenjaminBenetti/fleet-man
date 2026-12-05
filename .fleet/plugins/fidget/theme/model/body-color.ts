/** A colour the spinner's body can have, taken from the theme in use. */
export interface BodyColor {
  /** The name it is kept under. */
  id: string;
  /** The name the user reads. */
  label: string;
  /** The CSS variable of the theme that holds it. */
  variable: string;
}

/** The colours to choose from: the theme's accent and its palette. */
export const BODY_COLORS: readonly BodyColor[] = [
  { id: "accent", label: "Accent", variable: "--accent" },
  { id: "red", label: "Red", variable: "--c-red" },
  { id: "orange", label: "Orange", variable: "--c-orange" },
  { id: "yellow", label: "Yellow", variable: "--c-yellow" },
  { id: "green", label: "Green", variable: "--c-green" },
  { id: "cyan", label: "Cyan", variable: "--c-cyan" },
  { id: "blue", label: "Blue", variable: "--c-blue" },
  { id: "purple", label: "Purple", variable: "--c-purple" },
  { id: "pink", label: "Pink", variable: "--c-pink" },
];

/** The colour of a spinner nobody chose one for. */
export const DEFAULT_BODY_COLOR = "accent";

/**
 * The colour of a name.
 *
 * @param id - The name it is kept under.
 * @returns The colour; the accent for a name there is none of.
 */
export function bodyColorOf(id: string): BodyColor {
  return BODY_COLORS.find((c) => c.id === id) ?? BODY_COLORS[0]!;
}
