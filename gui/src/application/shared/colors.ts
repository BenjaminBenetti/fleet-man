// The panel's own colours, worked out from a theme's: platforms one can see on
// the ground, lines and text one can read on both and on the details, in every
// built-in theme (colors.test.ts).
import { contrast, mix } from "../../theme/color";
import { useLayoutEffect, useState, type RefObject } from "react";
import { usePanelDocument } from "../visibility";

type Css = Record<string, string>;
export type MapColors = Record<string, string>;

/** Moves `color` towards `ink` until it stands out from all of `on`. */
function reads(color: string, on: readonly string[], ratio: number, ink: string): string {
  for (let i = 0; i <= 40; i++) {
    const c = mix(color, ink, i / 40);
    if (on.every((b) => contrast(c, b) >= ratio)) return c;
  }
  return ink;
}
/** Moves `color` away from `from` until the two are `ratio` apart. */
function apart(color: string, from: string, ratio: number, towards: string): string {
  for (let i = 0; i <= 40; i++) {
    const c = mix(color, towards, i / 40);
    if (contrast(c, from) >= ratio) return c;
  }
  return towards;
}

export const LINE = 3, TEXT = 4.5;

export function mapColors(t: Css, dark: boolean): MapColors {
  const get = (k: string) => t[k] ?? "#808080", black = "#000000", white = "#ffffff";
  const ink = dark ? mix(get("text-strong"), white, 0.5) : mix(get("text-strong"), black, 0.35);
  // The ground lies below the platforms: darker than them in either mode.
  const ground = dark ? mix(get("bg"), black, 0.2) : apart(mix(get("bg"), get("text"), 0.035), mix(get("card"), white, 0.4), 1.13, get("text"));
  const plate = dark ? apart(mix(get("panel"), get("text"), 0.02), ground, 1.17, get("text")) : mix(get("card"), white, 0.4);
  const surfaces = [ground, plate, get("panel")];
  const line = (c: string) => reads(c, surfaces, LINE, ink), text = (c: string, on = surfaces) => reads(c, on, TEXT, ink);
  const top = dark ? apart(mix(plate, get("text"), 0.17), plate, 1.62, get("text")) : mix(plate, get("text"), 0.085);
  const accent = get("accent-text"), glyph = text(get("text-strong"), [top]);
  /** A block in trouble is not a shade of the others: its top is `ratio` apart from theirs. */
  const tinted = (tone: string, ratio: number) => { const c = apart(mix(top, tone, 0.45), top, ratio, dark ? tone : mix(tone, black, 0.3)); return contrast(c, top) >= ratio ? c : apart(c, top, ratio, dark ? white : black); };
  /** The mark on such a block: as the others have it when that can be read, else black or white. */
  const onto = (c: string) => { const m = reads(glyph, [c], LINE + 0.5, dark ? white : black); return contrast(m, c) >= LINE ? m : contrast(white, c) > contrast(black, c) ? white : black; };
  const danger = tinted(get("danger"), 2), warning = tinted(get("warning"), 1.7), wallLit = dark ? mix(top, get("text"), 0.05) : mix(plate, get("text"), 0.15), wall = dark ? mix(plate, black, 0.4) : mix(plate, get("text"), 0.48);
  const lines = line(mix(get("muted"), plate, 0.42)), offTop = mix(plate, get("text"), dark ? 0.09 : 0.055);
  return {
    ground, plate,
    "plate-edge": reads(get("border"), surfaces, dark ? 1.35 : 1.25, ink),
    "plate-side": dark ? mix(plate, black, 0.42) : mix(ground, get("text"), 0.2),
    "plate-side-lit": dark ? mix(plate, get("text"), 0.09) : mix(ground, get("text"), 0.06),
    // Lines and text on the ground and the platforms.
    line: lines,
    // What moves along a line is the line's own colour, only stronger: the accent is for what is selected.
    dot: dark ? mix(lines, white, 0.5) : mix(lines, black, 0.45),
    hot: line(accent), text: text(get("text")), name: text(get("text-strong")), note: text(get("muted")),
    success: line(get("success")), warning: line(get("warning")), danger: line(get("danger")), info: line(get("info")),
    "warning-text": text(get("warning")), "danger-text": text(get("danger")), "info-text": text(get("info")), "hot-text": text(accent),
    // A block: neutral, so that a colour on it always means a state.
    top, "top-rim": dark ? reads(mix(top, get("text"), 0.25), [plate], 2.4, ink) : reads(mix(top, get("text"), 0.35), [plate], 2.4, ink),
    "wall-lit": wallLit, wall,
    face: dark ? mix(top, plate, 0.25) : mix(plate, get("text"), 0.05), glyph, screen: dark ? mix(plate, black, 0.35) : mix(plate, get("text"), 0.14),
    // The same block when it is in trouble.
    "top-warning": warning, "top-danger": danger, "wall-warning": mix(wall, get("warning"), 0.26), "wall-danger": mix(wall, get("danger"), 0.36), "wall-lit-warning": mix(wallLit, warning, 0.5), "wall-lit-danger": mix(wallLit, danger, 0.6),
    "glyph-warning": onto(warning), "glyph-danger": onto(danger),
    // One that does not run is an outline; one that finished is a quiet slab.
    off: offTop, "off-rim": reads(mix(get("muted"), plate, 0.15), [plate], LINE + 0.4, ink), "off-glyph": reads(get("muted"), [offTop, plate], LINE, ink), done: offTop, "done-rim": reads(mix(get("muted"), plate, 0.5), [plate], 1.8, ink),
    shade: dark ? black : get("text"),
  };
}

/** The colours for a stylesheet: `--av-line` and so on. */
export const asVariables = (c: MapColors): Css => Object.fromEntries(Object.entries(c).map(([k, v]) => [`--av-${k}`, v]));

const NAMES = ["bg", "panel", "card", "border", "text", "text-strong", "muted", "accent-text", "success", "warning", "danger", "info"];
function read(doc: Document): Css {
  const style = getComputedStyle(doc.documentElement), css: Css = {};
  for (const n of NAMES) css[n] = style.getPropertyValue(`--${n}`).trim();
  return asVariables(mapColors(css, doc.documentElement.dataset.mode === "dark"));
}
/** The panel's colours for the window it is in, following a change of theme. */
export function useColors(at: RefObject<HTMLElement | null>): Css {
  const [css, set] = useState<Css>({});
  const location = usePanelDocument();
  useLayoutEffect(() => {
    const doc = location ?? at.current?.ownerDocument;
    if (!doc) return;
    const now = () => set((old) => { const next = read(doc); return JSON.stringify(old) === JSON.stringify(next) ? old : next; });
    now();
    const watch = new MutationObserver(now);
    watch.observe(doc.documentElement, { attributes: true, attributeFilter: ["style", "data-theme", "data-mode"] });
    return () => watch.disconnect();
  }, [at, location]);
  return css;
}
