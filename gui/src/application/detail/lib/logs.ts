import type { LogLine } from "../../model";

export type Level = LogLine["level"];
const LEVELS: readonly Level[] = ["debug", "info", "warn", "error"];

/** The same scope supplies the counts and the rows, before search and level. */
export function logsFor(lines: readonly LogLine[], scope: ReadonlySet<string> | string): LogLine[] {
  return typeof scope === "string" ? lines.filter((l) => l.traceId === scope) : lines.filter((l) => scope.has(l.node));
}

export function filterLogs(lines: readonly LogLine[], f: { level: Level; query: string }): LogLine[] {
  const least = LEVELS.indexOf(f.level);
  const query = f.query.trim().toLowerCase();
  return lines.filter((l) => LEVELS.indexOf(l.level) >= least && (!query || l.text.toLowerCase().includes(query)));
}

/** Keep the exception beside the error even when the engine split the stack
 * into lines. A retry warning shouldn't hide why the last attempt failed. */
export function lastProblem(lines: readonly LogLine[], node: string): LogLine | undefined {
  let at = -1;
  for (let i = lines.length - 1; i >= 0; i--) {
    const l = lines[i]!;
    if (l.node !== node) continue;
    if (at !== -1 && !!l.previous !== !!lines[at]!.previous) break;
    if (l.level === "error") { at = i; break; }
    if (at === -1 && l.level === "warn") at = i;
  }
  if (at === -1) return;
  // The last error can be a stack frame or a database statement.
  // Find the start before taking the bounded preview.
  const last = lines[at]!;
  const sameRun = (l: LogLine) => l.node === node && !!l.previous === !!last.previous;
  const gap = (i: number) => {
    // A panic or a startup diagnostic can span paragraphs. Never
    // make a blank line the start of a preview from a truncated log.
    const before = lines[i - 1], next = lines[i + 1];
    return !lines[i]!.text.trimEnd() && before && sameRun(before) && before.level === last.level
      && next && sameRun(next) && next.level === last.level && /^(?:\s|goroutine \d+ \[)/.test(next.text);
  };
  const continues = (i: number) => {
    const l = lines[i]!;
    if (!sameRun(l)) return false;
    // Ignore trailing space only for classifying the line.
    const text = l.text.trimEnd();
    // Older daemons can send these with a different level.
    if (/^(?:\s+at\s|Caused by: |[\w.$]+(?:Error|Exception)\b)/.test(text)) return true;
    if (!text) return gap(i);
    if (l.level !== last.level) return false;
    return /^(?:\s|Traceback \(most recent call last\)|goroutine \d+ \[|created by )/.test(text)
      || (text.endsWith(")") && /^(?:panic\(|[^\s.]+\.\S*\()/.test(text))
      || /(?:^|\] +(?:\S+@\S+ +)?)(?:DETAIL|HINT|CONTEXT|STATEMENT|QUERY|LOCATION):/.test(text);
  };
  while (at > 0 && continues(at)) {
    const before = lines[at - 1]!;
    if (!sameRun(before) || (before.level !== last.level && !gap(at - 1))) break;
    at--;
  }
  const problem = lines[at]!;
  let text = problem.text;
  for (let i = at + 1; i < lines.length && i <= at + 4 && text.length < 2000; i++) {
    if (!continues(i)) break;
    text += "\n" + lines[i]!.text;
  }
  return { ...problem, text: text.slice(0, 2000) };
}

export interface Part { text: string; hit: boolean }

/** `text` in pieces, with those that match the search marked. */
export function searchParts(text: string, query: string): Part[] {
  const q = query.trim().toLowerCase();
  if (!q) return [{ text, hit: false }];
  const low = text.toLowerCase(), parts: Part[] = [];
  // Lowercasing can expand a letter (İ → i + combining dot). Only then
  // do search positions need translating back into the original line.
  const offsets = low.length !== text.length ? [] as number[] : undefined;
  if (offsets) {
    for (let i = 0; i < text.length; i++) {
      const size = text[i]!.toLowerCase().length;
      for (let j = 0; j < size; j++) offsets.push(i);
    }
  }
  let from = 0;
  for (let at = low.indexOf(q); at >= 0; at = low.indexOf(q, at + q.length)) {
    const start = offsets?.[at] ?? at;
    const end = offsets ? offsets[at + q.length - 1]! + 1 : at + q.length;
    if (start > from) parts.push({ text: text.slice(from, start), hit: false });
    parts.push({ text: text.slice(start, end), hit: true });
    from = end;
  }
  if (from < text.length) parts.push({ text: text.slice(from), hit: false });
  return parts;
}

/** The rows a text takes when it wraps after `columns` characters. */
export function rowsOf(text: string, columns: number): number {
  let rows = 0;
  for (let from = 0; from <= text.length; ) {
    let to = text.indexOf("\n", from);
    if (to < 0) to = text.length;
    rows += Math.max(1, Math.ceil((to - from) / Math.max(1, columns)));
    from = to + 1;
  }
  return rows;
}
