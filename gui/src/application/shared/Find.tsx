import { Search, X } from "lucide-react";
import type { KeyboardEvent, Ref } from "react";
import { cx, IconButton } from "./kit";

/** A search field. Escape first clears it, and only then means anything else. */
export function Find({ value, onValue, label, hint = label, note, className, onKeyDown, ref }: { value: string; onValue: (v: string) => void; label: string; hint?: string; /** How the search does: "1 of 3". */ note?: string; className?: string; onKeyDown?: (e: KeyboardEvent<HTMLInputElement>) => void; ref?: Ref<HTMLInputElement> }) {
  return (
    <label className={cx("av-find", className)}>
      <Search size={13} aria-hidden />
      <input
        ref={ref} value={value} placeholder={hint} aria-label={label} spellCheck={false} onChange={(e) => onValue(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape" && value) {
            e.preventDefault();
            e.stopPropagation();
            onValue("");
          } else onKeyDown?.(e);
        }}
      />
      {note && <span className="av-find-note" aria-live="polite">{note}</span>}
      {value && <IconButton size="sm" tip="Clear" icon={<X size={12} />} onClick={() => onValue("")} />}
    </label>
  );
}
