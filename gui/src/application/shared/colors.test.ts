import { contrast } from "../../theme/color";
import { resolveTheme } from "../../theme/resolve";
import { THEMES } from "../../theme/themes";
import { describe, expect, test } from "vitest";
import { LINE, mapColors, TEXT } from "./colors";

test("there are themes to check", () => expect(THEMES.length).toBeGreaterThan(10));

describe.each(THEMES.map((t) => [t.id, t] as const))("%s", (_id, theme) => {
  const c = mapColors(resolveTheme(theme).css, theme.dark), on = ["ground", "plate"];
  const least = (names: string[], under: string[], ratio: number) => { for (const n of names) for (const u of under) expect(contrast(c[n]!, c[u]!), `${n} ${c[n]} on ${u} ${c[u]}`).toBeGreaterThanOrEqual(ratio); };
  test("lines and marks stand out from the platforms and the ground", () => least(["line", "dot", "hot", "success", "warning", "danger", "info"], on, LINE));
  test("text can be read on both", () => least(["text", "name", "note", "warning-text", "danger-text", "info-text", "hot-text"], on, TEXT));
  test("what is on a block can be read on it, also when it is tinted", () => { least(["glyph"], ["top"], TEXT); least(["glyph"], ["face"], LINE); least(["glyph-warning"], ["top-warning"], LINE); least(["glyph-danger"], ["top-danger"], LINE); least(["off-glyph"], ["off", "plate"], LINE); });
  test("a block that fails is not a shade of the others", () => { least(["top-danger"], ["top"], 2); least(["top-warning"], ["top"], 1.69); });
  test("a platform is not the ground, and a block has an edge", () => { least(["plate"], ["ground"], 1.1); least(["top-rim"], ["plate"], 2.4); least(["off-rim"], ["plate"], LINE); });
  test("a line is not the colour of what is selected", () => { expect(c["line"]).not.toBe(c["hot"]); expect(c["dot"]).not.toBe(c["hot"]); });
});
