import { describe, expect, it } from "vitest";
import { DIACRITICS, hasPlaceholder, PLACEHOLDER_TEXT, placeholderRuns, type Cell } from "./placeholders";

const P = PLACEHOLDER_TEXT;
const d = (n: number) => String.fromCodePoint(DIACRITICS[n]!);

/** A line of cells: text cells, and placeholder cells of an image id. */
function line(cells: (string | [string, number])[]): (x: number) => Cell {
  return (x) => {
    const c = cells[x];
    if (c === undefined) return { chars: "", fg: undefined };
    return typeof c === "string" ? { chars: c, fg: undefined } : { chars: c[0], fg: c[1] };
  };
}

describe("placeholderRuns", () => {
  it("has kitty's 297 diacritics", () => {
    expect(DIACRITICS.length).toBe(297);
    expect(DIACRITICS.slice(0, 6)).toEqual([0x305, 0x30d, 0x30e, 0x310, 0x312, 0x33d]);
  });

  it("reads Codex's rows: a row mark on the first cell only", () => {
    // id 0x800101, row 2, eight columns, after two cells of text.
    const cells: (string | [string, number])[] = ["a", "b", [P + d(2), 0x800101], ...Array.from({ length: 7 }, (): [string, number] => [P, 0x800101]), "c"];
    expect(placeholderRuns(line(cells), 11)).toEqual([{ x: 2, width: 8, id: 0x800101, row: 2, col: 0 }]);
  });

  it("reads rows and columns given in full", () => {
    const cells: [string, number][] = [
      [P + d(1) + d(0), 42],
      [P + d(1) + d(1), 42],
      [P + d(1) + d(5), 42],
    ];
    expect(placeholderRuns(line(cells), 3)).toEqual([
      { x: 0, width: 2, id: 42, row: 1, col: 0 },
      { x: 2, width: 1, id: 42, row: 1, col: 5 },
    ]);
  });

  it("takes the top byte of the id from a third diacritic, and the cells after", () => {
    const cells: [string, number][] = [[P + d(0) + d(0) + d(2), 42], [P, 42]];
    expect(placeholderRuns(line(cells), 2)).toEqual([{ x: 0, width: 2, id: 42 + (2 << 24), row: 0, col: 0 }]);
  });

  it("starts anew at another colour, a cell between, or another row", () => {
    const cells: (string | [string, number])[] = [[P + d(0), 1], [P, 2], " ", [P, 2], [P + d(0), 2], [P + d(3), 2]];
    expect(placeholderRuns(line(cells), 6)).toEqual([
      { x: 0, width: 1, id: 1, row: 0, col: 0 },
      { x: 1, width: 1, id: 2, row: 0, col: 0 },
      { x: 3, width: 2, id: 2, row: 0, col: 0 },
      { x: 5, width: 1, id: 2, row: 3, col: 0 },
    ]);
  });

  it("shows nothing for a placeholder in the default colour", () => {
    expect(placeholderRuns(line([[P, 0]].map(([c]) => c as string)), 1)).toEqual([]);
  });
});

describe("hasPlaceholder", () => {
  const enc = new TextEncoder();
  it("finds the placeholder's UTF-8 in output", () => {
    expect(hasPlaceholder(enc.encode(`ab\x1b[38;2;1;2;3m${P}̅`))).toBe(true);
    expect(hasPlaceholder(enc.encode("plain text, and other planes: \u{10EEED}\u{1F600}"))).toBe(false);
  });
});
