// The measures of the ground, in units: multiples of the routing grid. A cell
// holds a block, its label below it and the ground its block hides behind it,
// with streets for the lines between.
export const ROW = 3;
/** A column is wider on a large map: that is drawn smaller, with larger names. */
export const COL = 2.5, WIDE_COL = 2.75;
export const colFor = (items: number): number => (items > 30 ? WIDE_COL : COL);
export const EDGE = { side: 1, back: 1.25, front: 1.5 } as const;
/** A sidebar's map: collapsed groups below each other, named at their side. */
export const STRIP = { w: 5.25, h: 1.75, gap: 1, x: 1.35, y: 0.95 } as const;
export const GAP = { x: 0.75, y: 1 } as const;
