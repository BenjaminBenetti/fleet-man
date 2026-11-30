interface Exact {
  parse(text: string, reviver: (key: string, value: unknown, context: { source?: string }) => unknown): unknown;
  rawJSON(text: string): unknown;
}

/** Parses JSON, keeping the numbers a double cannot hold as they are written. */
export function parseExact(text: string): unknown {
  const json = JSON as unknown as Exact;
  return json.parse(text, (_key, value, { source }) => (typeof value === "number" && source !== undefined && String(value) !== source ? json.rawJSON(source) : value));
}
