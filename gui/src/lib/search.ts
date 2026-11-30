// How the palette ranks what it finds.
export interface Searchable {
  title: string;
  group: string;
  words?: string;
}

/** How well the words match: each must be in the text, the title counting most
 * and its start more than its middle. -1 when one is missing. */
export function score(c: Searchable, words: string[]): number {
  const title = c.title.toLowerCase();
  const rest = `${c.group} ${c.words ?? ""}`.toLowerCase();
  let s = title === words.join(" ") ? 4 : 0;
  for (const w of words) {
    const at = title.indexOf(w);
    if (at === 0) s += 6;
    else if (at > 0) s += startsWord(title, w) ? 4 : 2;
    else if (startsWord(` ${rest}`, w)) s += 3;
    else if (rest.includes(w)) s += 1;
    else return -1;
  }
  return s;
}

/** Whether a word of the text starts with w. */
function startsWord(text: string, w: string): boolean {
  for (let at = text.indexOf(w); at >= 0; at = text.indexOf(w, at + 1)) if (at > 0 && /[^\p{L}\p{N}]/u.test(text[at - 1]!)) return true;
  return false;
}

/** The best matches; the earlier of two that match alike comes first. */
export function search<T extends Searchable>(items: T[], query: string, max: number): T[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  return items
    .map((c, i) => ({ c, s: score(c, words), i }))
    .filter((x) => x.s >= 0)
    .sort((a, b) => b.s - a.s || a.i - b.i)
    .slice(0, max)
    .map((x) => x.c);
}
