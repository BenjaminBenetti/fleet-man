import { IconButton, openMenu, Segmented, type MenuItem } from "fleet";
import { Ellipsis, Eraser, ScanEye } from "lucide-react";
import type { MouseEvent } from "react";
import { ARM_CHOICES } from "../../spinner/model/spinner-design";
import { ColorSwatches } from "./color-swatches";

/** What {@link SpinnerToolbar} is given. */
interface SpinnerToolbarProps {
  /** The name of the body's colour. */
  color: string;
  /** How many arms the spinner has. */
  arms: number;
  /**
   * The user chose a colour.
   *
   * @param id - The colour's name.
   */
  onColor: (id: string) => void;
  /**
   * The user chose a number of arms.
   *
   * @param arms - How many.
   */
  onArms: (arms: number) => void;
  /** The user wants the usual point of view back. */
  onResetView: () => void;
  /** The user wants to forget the records. */
  onResetRecords: () => void;
}

/** The numbers of arms, as the choices of a segmented control. */
const ARM_OPTIONS = ARM_CHOICES.map((n) => ({ value: String(n), label: String(n), tip: `${n} arms` }));

/**
 * The strip above the picture: what the spinner looks like.
 *
 * @param props - The choices made and what to do when they change.
 * @returns The strip.
 */
export function SpinnerToolbar({ color, arms, onColor, onArms, onResetView, onResetRecords }: SpinnerToolbarProps) {
  const more = (event: MouseEvent<HTMLButtonElement>) => {
    const items: MenuItem[] = [
      { label: "Reset view", icon: <ScanEye size={14} />, hint: "Double-click", run: onResetView },
      { separator: true },
      { label: "Forget records…", icon: <Eraser size={14} />, danger: true, run: onResetRecords },
    ];
    openMenu(event.currentTarget, items);
  };
  return (
    <div className="fidget-toolbar">
      <ColorSwatches value={color} onChange={onColor} />
      <div className="fidget-toolbar-end">
        <Segmented value={String(arms)} options={ARM_OPTIONS} onChange={(value) => onArms(Number(value))} />
        <IconButton tip="More" icon={<Ellipsis size={16} />} onClick={more} />
      </div>
    </div>
  );
}
