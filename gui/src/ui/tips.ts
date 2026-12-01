import type { ReactNode } from "react";

/** What to show on an element instead of its `data-tip` text. */
const tips = new WeakMap<Element, ReactNode>();

export const richTip = (el: Element): ReactNode => tips.get(el);

export function setRichTip(el: Element | null, tip: ReactNode): void {
  if (!el) return;
  if (tip) tips.set(el, tip);
  else tips.delete(el);
}
