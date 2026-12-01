// Puts the stack of a plugin's error back in terms of its source.

interface SourceMap {
  sources: string[];
  mappings: string;
}

/** Where columns of a line come from: its column, the source, its line, its column. */
type Segment = [number, number, number, number];

const DIGITS = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

export function decode(mappings: string): Segment[][] {
  let source = 0, line = 0, column = 0;
  return mappings.split(";").map((l) => {
    let at = 0;
    const out: Segment[] = [];
    for (const field of l.split(",")) {
      if (!field) continue;
      const n = numbers(field);
      at += n[0] ?? 0;
      if (n.length < 4) continue;
      out.push([at, (source += n[1]!), (line += n[2]!), (column += n[3]!)]);
    }
    return out;
  });
}

function numbers(field: string): number[] {
  const out: number[] = [];
  let value = 0, shift = 0;
  for (const c of field) {
    const d = DIGITS.indexOf(c);
    value += (d & 31) << shift;
    if (d & 32) shift += 5;
    else {
      out.push(value & 1 ? -(value >> 1) : value >> 1);
      value = shift = 0;
    }
  }
  return out;
}

/** Where a place of the bundle comes from; lines and columns count from 1. */
export function original(map: SourceMap, lines: Segment[][], line: number, column: number): string | undefined {
  let best: Segment | undefined;
  for (const s of lines[line - 1] ?? []) if (s[0] <= column - 1) best = s;
  const source = best && map.sources[best[1]];
  return source ? `${source}:${best![2] + 1}:${best![3] + 1}` : undefined;
}

const cache = new Map<string, Promise<{ map: SourceMap; lines: Segment[][] } | undefined>>();

function mapOf(url: string) {
  let m = cache.get(url);
  if (!m) {
    if (cache.size > 20) cache.clear();
    cache.set(url, (m = read(url).catch(() => undefined)));
  }
  return m;
}

async function read(url: string) {
  const code = await (await fetch(url)).text();
  const at = code.lastIndexOf("base64,");
  if (at < 0) return undefined;
  const raw = Uint8Array.from(atob(code.slice(at + 7).trim()), (c) => c.charCodeAt(0));
  const map = JSON.parse(new TextDecoder().decode(raw)) as SourceMap;
  return { map, lines: decode(map.mappings) };
}

const PLACE = /(fleet-gui:\/\/app\/plugins\/[a-z0-9-]+\/[0-9a-f]{16}\.js)(?:\?\d+)?:(\d+):(\d+)/g;

/** The stack with the places of bundles given as places of their source. */
export async function mapped(stack: string): Promise<string> {
  const places = new Map<string, string>();
  for (const [place, url, line, column] of stack.matchAll(PLACE)) {
    const m = await mapOf(url!);
    const o = m && original(m.map, m.lines, Number(line), Number(column));
    if (o) places.set(place, o);
  }
  return stack.replace(PLACE, (place) => places.get(place) ?? place);
}
