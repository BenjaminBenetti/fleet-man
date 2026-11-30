// Where submenus go, and which separators a menu keeps.

export type MenuSide = "left" | "right";

const GAP = 2;
const MARGIN = 6;

/** Places a submenu beside its item: on the side the menus already go to, else
 * on the other one when only that has room. */
export function beside(item: { left: number; right: number }, width: number, room: number, side: MenuSide): { x: number; side: MenuSide } {
  const right = item.right + GAP;
  const left = item.left - GAP - width;
  const fits = { right: right + width + MARGIN <= room, left: left >= MARGIN };
  const other = side === "right" ? "left" : "right";
  const to = !fits[side] && fits[other] ? other : side;
  return { x: to === "right" ? right : left, side: to };
}

/** Drops the separators at the ends of a menu and its submenus. */
export function trimSeparators<T extends { separator?: boolean; items?: T[] }>(items: T[]): T[] {
  const kept = items.map((i) => (i.items ? { ...i, items: trimSeparators(i.items) } : i));
  while (kept[0]?.separator) kept.shift();
  while (kept.at(-1)?.separator) kept.pop();
  return kept;
}
