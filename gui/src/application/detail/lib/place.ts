/** Where the detail goes: beside the map, below it, or in its place. */
export type Mode = "beside" | "below" | "cover";

export function placeFor(width: number, height: number): Mode {
  if (width >= 900) return "beside";
  if (width < 480) return "cover";
  if (height >= 460) return "below";
  return width >= 700 ? "beside" : "cover";
}

const MAP = { beside: 260, below: 150 }, DETAIL = { beside: 340, below: 180 };

/** The detail's size in pixels: the share the user chose, with room left for both. */
export function sizeFor(mode: "beside" | "below", whole: number, share: number): number {
  return Math.round(Math.max(Math.min(DETAIL[mode], whole / 2), Math.min(whole - MAP[mode], whole * share)));
}
