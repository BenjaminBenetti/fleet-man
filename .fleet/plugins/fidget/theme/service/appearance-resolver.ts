import type { Appearance, MaterialLook } from "../../render/model/render-frame";
import { mix, scale, type Vec3 } from "../../render/math/vec3";
import { Material } from "../../spinner/model/material";
import type { BodyColor } from "../model/body-color";
import type { ColorParser } from "./color-parser";

/** What of a theme the picture is made from. */
export interface ThemeColors {
  /** Whether it is a dark theme. */
  dark: boolean;
  /** Its CSS variables, by name with the dashes. */
  css: Record<string, string>;
}

/** The colour of a body whose colour the theme does not tell. */
const FALLBACK_BODY: Vec3 = [0.1, 0.25, 0.8];

const WHITE: Vec3 = [1, 1, 1];

/**
 * Makes the picture's colours and light of a theme: the body takes a colour
 * of the theme, and the room around the spinner is as bright as the theme is.
 */
export class AppearanceResolver {
  // ===========================================
  // Fields
  // ===========================================

  private readonly parser: ColorParser;

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param parser - Reads the theme's colours.
   */
  constructor(parser: ColorParser) {
    this.parser = parser;
  }

  // ===========================================
  // Public methods
  // ===========================================

  /**
   * The look of the picture.
   *
   * @param theme - The theme in use.
   * @param bodyColor - The colour chosen for the body.
   * @returns The colours and the light.
   */
  resolve(theme: ThemeColors, bodyColor: BodyColor): Appearance {
    const body = this.parser.parse(theme.css[bodyColor.variable] ?? "") ?? FALLBACK_BODY;
    const table = this.parser.parse(theme.css["--bg"] ?? "") ?? (theme.dark ? [0.02, 0.02, 0.03] : [0.9, 0.9, 0.9]);
    const materials: MaterialLook[] = [];
    materials[Material.Body] = { albedo: body, metallic: 0, roughness: 0.22, brushed: 0 };
    materials[Material.Steel] = { albedo: [0.74, 0.76, 0.79], metallic: 1, roughness: 0.2, brushed: 0.35 };
    materials[Material.Shield] = { albedo: [0.035, 0.037, 0.045], metallic: 0, roughness: 0.45, brushed: 0 };
    materials[Material.Cap] = { albedo: [0.83, 0.84, 0.86], metallic: 1, roughness: 0.3, brushed: 1 };
    return theme.dark
      ? { materials, sky: [0.5, 0.54, 0.62], ground: mix(scale(table, 1.6), [0.05, 0.05, 0.06], 0.5), ambient: 1, lamps: 1.05, shadow: 0.62 }
      : { materials, sky: [0.8, 0.81, 0.83], ground: scale(mix(table, WHITE, 0.25), 0.6), ambient: 1, lamps: 1, shadow: 0.34 };
  }
}
