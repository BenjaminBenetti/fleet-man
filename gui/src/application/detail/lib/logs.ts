import type { LogLine } from "../../model";

export type Level = LogLine["level"];
export const LEVELS: readonly Level[] = ["debug", "info", "warn", "error"];

export interface LogFilter {
  /** Lines of these containers only. */
  nodes?: ReadonlySet<string>;
  /** Lines of this level and worse. */
  level: Level;
  query: string;
  traceId?: string;
}

export function filterLogs(lines: readonly LogLine[], f: LogFilter): LogLine[] {
  const least = LEVELS.indexOf(f.level);
  const query = f.query.trim().toLowerCase();
  return lines.filter((l) => (!f.nodes || f.nodes.has(l.node)) && (!f.traceId || l.traceId === f.traceId) && LEVELS.indexOf(l.level) >= least && (!query || l.text.toLowerCase().includes(query)));
}

export interface Part { text: string; hit: boolean }

/** `text` in pieces, with those that match the search marked. */
export function searchParts(text: string, query: string): Part[] {
  const q = query.trim().toLowerCase();
  if (!q) return [{ text, hit: false }];
  const low = text.toLowerCase(), parts: Part[] = [];
  // Letters whose lower case has another length would shift every hit.
  if (low.length !== text.length) return [{ text, hit: low.includes(q) }];
  let from = 0;
  for (let at = low.indexOf(q); at >= 0; at = low.indexOf(q, from)) {
    if (at > from) parts.push({ text: text.slice(from, at), hit: false });
    parts.push({ text: text.slice(at, at + q.length), hit: true });
    from = at + q.length;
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
