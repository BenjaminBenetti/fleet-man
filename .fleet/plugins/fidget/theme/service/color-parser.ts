import type { Vec3 } from "../../render/math/vec3";

/** Reads colours as CSS writes them. */
export interface ColorParser {
  /**
   * @param css - A colour in any way CSS can write one: `#1e66f5`, `rgb(…)`, `color-mix(…)`.
   * @returns Its red, green and blue as linear light from 0 to 1, or nothing when it is no colour.
   */
  parse(css: string): Vec3 | undefined;
}

/**
 * Reads a colour by painting a pixel with it and looking at the pixel, so
 * that the browser does the reading.
 */
export class CanvasColorParser implements ColorParser {
  // ===========================================
  // Fields
  // ===========================================

  private readonly context: CanvasRenderingContext2D | null;
  private readonly known = new Map<string, Vec3 | undefined>();

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param document - The document to make the pixel in.
   */
  constructor(document: Document) {
    const canvas = document.createElement("canvas");
    canvas.width = 1;
    canvas.height = 1;
    this.context = canvas.getContext("2d", { willReadFrequently: true });
  }

  // ===========================================
  // ColorParser
  // ===========================================

  /** @inheritdoc */
  parse(css: string): Vec3 | undefined {
    if (!this.known.has(css)) this.known.set(css, this.read(css));
    return this.known.get(css);
  }

  // ===========================================
  // Private methods
  // ===========================================

  /**
   * Paints the pixel and looks at it.
   *
   * @param css - A colour as CSS writes it.
   * @returns The colour as linear light, or nothing when CSS does not know it.
   */
  private read(css: string): Vec3 | undefined {
    const context = this.context;
    if (!context) return undefined;
    // An invalid colour leaves the fill style as it was: tell by two different ones.
    context.fillStyle = "#000000";
    context.fillStyle = css;
    const first = context.fillStyle;
    context.fillStyle = "#ffffff";
    context.fillStyle = css;
    if (first !== context.fillStyle) return undefined;
    context.clearRect(0, 0, 1, 1);
    context.fillRect(0, 0, 1, 1);
    const [r = 0, g = 0, b = 0] = context.getImageData(0, 0, 1, 1).data;
    return [toLinear(r / 255), toLinear(g / 255), toLinear(b / 255)];
  }
}

/**
 * Takes the screen's curve out of a colour's channel.
 *
 * @param value - A channel as sRGB writes it, from 0 to 1.
 * @returns The light it stands for, from 0 to 1.
 */
export function toLinear(value: number): number {
  return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
}
