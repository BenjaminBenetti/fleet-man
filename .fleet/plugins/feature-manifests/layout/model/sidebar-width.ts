// How wide the library column is beside the open manifest: its default, the
// bounds a drag keeps it in, and the CSS variables that carry them to the grid.
import type { CSSProperties } from "react";

// ===========================================
// Constants
// ===========================================

/** The library's width until the user drags it, in px: 300 px and a quarter more. */
export const DEFAULT_SIDEBAR_WIDTH = 375;

/** The narrowest the library can be dragged, in px. */
export const MIN_SIDEBAR_WIDTH = 220;

/** The narrowest the open manifest may be left beside it, in px. */
export const MIN_MAIN_WIDTH = 320;

/** How far one arrow key moves the border, in px. */
export const KEY_STEP = 16;

/** The CSS variable on the pane's body that holds the library's width. */
export const SIDEBAR_VAR = "--fm-list-w";

// ===========================================
// Functions
// ===========================================

/**
 * The widest the library can be in a body this wide.
 * @param total The body's width, in px.
 * @returns What leaves {@link MIN_MAIN_WIDTH} for the open manifest.
 */
export function maxSidebarWidth(total: number): number {
  return total - MIN_MAIN_WIDTH;
}

/**
 * A width kept within the bounds of a body this wide, as the stylesheet's
 * `clamp()` keeps it: the minimum wins when the body is too narrow for both.
 * @param width The wanted width, in px.
 * @param total The body's width, in px.
 * @returns The width, whole pixels, between the bounds.
 */
export function clampSidebarWidth(width: number, total: number): number {
  return Math.round(Math.max(MIN_SIDEBAR_WIDTH, Math.min(width, maxSidebarWidth(total))));
}

/**
 * The CSS variables that size the library column: its width and the bounds
 * the stylesheet clamps it to while the pane is resized.
 * @param width The library's width as kept, in px.
 * @returns The style for the pane's body.
 */
export function sidebarStyle(width: number): CSSProperties {
  return {
    [SIDEBAR_VAR]: `${width}px`,
    "--fm-list-min": `${MIN_SIDEBAR_WIDTH}px`,
    "--fm-main-min": `${MIN_MAIN_WIDTH}px`,
  } as CSSProperties;
}
