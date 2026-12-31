// A line above the map: what is missing on it, and what to do about it.
import { X } from "lucide-react";
import type { ReactNode } from "react";
import { cx, IconButton, type Tone } from "../shared/kit";

export function Banner({ icon, tone, children, action, onDismiss }: { icon: ReactNode; tone: Tone; children: ReactNode; action?: ReactNode; onDismiss?: () => void }) {
  return (
    <div className={cx("av-banner", `tone-${tone}`)} role="status">
      {icon}
      <div><p>{children}</p>{action}</div>
      {onDismiss && <IconButton size="sm" tip="Hide this" icon={<X size={14} />} onClick={onDismiss} />}
    </div>
  );
}
