/** The way of a request over the map, by the ids of the application's nodes and edges. */
export interface Highlight {
  nodes: string[];
  edges: string[];
  /** The node of the call the user looks at. */
  focus?: string;
  /** What to write on its lines: how long the calls took. */
  notes?: Readonly<Record<string, string>>;
  /** Where it went wrong: on a line, or in a node itself. */
  wrong?: { edge?: string; node?: string };
}
