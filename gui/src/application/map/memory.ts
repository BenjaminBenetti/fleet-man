// What survives switching instances and restarting the GUI. Preferences can
// come from another build of the app, so check them before laying out a grid.
import { LIMITS, ZOOM, type Camera } from "./camera";
import { COL, WIDE_COL } from "./grid";
import { height, width, type Places } from "./world";

export interface MapMemory {
  /** Without a camera the map opens fitted. */
  camera?: Camera;
  places?: Places;
  collapsed?: string[];
  /** Include connections used to send telemetry to the collector. */
  plumbing?: boolean;
  /** Without a preference, the density of the map decides. */
  lines?: "all" | "pointed";
}

export function restore(memory?: MapMemory): MapMemory {
  const { camera, places, collapsed, lines, plumbing } = memory ?? {};
  if (places && !validPlaces(places)) return {};
  const out: MapMemory = {};
  if (places) out.places = places;
  if (Array.isArray(collapsed) && collapsed.every((id) => typeof id === "string")) out.collapsed = collapsed;
  if (typeof plumbing === "boolean") out.plumbing = plumbing;
  if (lines === "all" || lines === "pointed") out.lines = lines;
  if (camera && typeof camera.auto === "boolean" && Number.isFinite(camera.x) && Number.isFinite(camera.y)
    && inRange(camera.yaw, ...LIMITS.yaw) && inRange(camera.pitch, ...LIMITS.pitch)
    && inRange(camera.zoom, ZOOM.least, ZOOM.most)) out.camera = camera;
  return out;
}

const inRange = (n: number, min: number, max: number) => Number.isFinite(n) && n >= min && n <= max;
const record = (o: unknown) => !!o && typeof o === "object" && !Array.isArray(o);

function validPlaces({ plots, spots, strip, col = COL }: Places): boolean {
  if (!record(plots) || !record(spots) || (strip !== undefined && typeof strip !== "boolean") || (col !== COL && col !== WIDE_COL)) return false;
  // A corrupt extent would turn into a very large routing grid. Its storage
  // costs about 64 bytes per quarter-unit cell.
  let x0 = 0, y0 = 0, x1 = 0, y1 = 0;
  for (const p of Object.values(plots)) {
    if (!p || !Number.isFinite(p.x) || !Number.isFinite(p.y) || !Number.isInteger(4 * p.x) || !Number.isInteger(4 * p.y)
      || !Number.isInteger(p.rows) || !Number.isInteger(p.cols) || p.rows < 1 || p.cols < 1) return false;
    x0 = Math.min(x0, p.x);
    y0 = Math.min(y0, p.y);
    x1 = Math.max(x1, p.x + width(p.cols, col));
    y1 = Math.max(y1, p.y + height(p.rows));
  }
  if ((x1 - x0 + 4) * (y1 - y0 + 4) > 64_000) return false;
  for (const s of Object.values(spots)) {
    if (!s || typeof s.g !== "string" || !Object.hasOwn(plots, s.g) || !Number.isInteger(s.c) || !Number.isInteger(s.r)) return false;
    const p = plots[s.g]!;
    if (s.c < 0 || s.c >= p.cols || s.r < 0 || s.r >= p.rows) return false;
  }
  return true;
}
