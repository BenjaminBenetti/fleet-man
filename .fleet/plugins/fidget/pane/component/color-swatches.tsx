import { cx } from "fleet";
import type { CSSProperties } from "react";
import { BODY_COLORS } from "../../theme/model/body-color";

/** What {@link ColorSwatches} is given. */
interface ColorSwatchesProps {
  /** The name of the colour that is chosen. */
  value: string;
  /**
   * The user chose a colour.
   *
   * @param id - The colour's name.
   */
  onChange: (id: string) => void;
}

/**
 * A row of dots to choose the body's colour from.
 *
 * @param props - The colour chosen and what to do when another is.
 * @returns The row.
 */
export function ColorSwatches({ value, onChange }: ColorSwatchesProps) {
  return (
    <div className="fidget-swatches" role="radiogroup" aria-label="Colour">
      {BODY_COLORS.map((color) => (
        <button
          key={color.id}
          type="button"
          role="radio"
          aria-checked={color.id === value}
          aria-label={color.label}
          data-tip={color.label}
          className={cx("fidget-swatch", color.id === value && "is-on")}
          style={{ "--fidget-swatch": `var(${color.variable})` } as CSSProperties}
          onClick={() => onChange(color.id)}
        />
      ))}
    </div>
  );
}
