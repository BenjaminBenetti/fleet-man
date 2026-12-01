// Signals by name, and the latest value of each.

export class Bus {
  private listeners = new Map<string, Set<(v: never) => void>>();
  private last = new Map<string, unknown>();

  /** own are the names that are the window's; others have to have a colon. */
  constructor(private readonly own: readonly string[], private readonly failed: (e: unknown) => void) {}

  check(name: string): void {
    if (!this.own.includes(name) && !/^[^:]+:./.test(name)) {
      throw new Error(`no signal "${name}": there are ${this.own.join(", ")}, and a plugin's own with a colon in the name ("my-pane:picked")`);
    }
  }

  isOwn(name: string): boolean {
    return this.own.includes(name);
  }

  latest(name: string): unknown {
    this.check(name);
    return this.last.get(name);
  }

  on(name: string, fn: (v: never) => void): () => void {
    this.check(name);
    let set = this.listeners.get(name);
    if (!set) this.listeners.set(name, (set = new Set()));
    // The same function may listen twice.
    const own = (v: never) => fn(v);
    set.add(own);
    return () => void set.delete(own);
  }

  start(name: string, value: unknown): void {
    this.last.set(name, value);
  }

  tell(name: string, value: unknown): void {
    this.last.set(name, value);
    for (const fn of [...(this.listeners.get(name) ?? [])]) {
      try {
        fn(value as never);
      } catch (e) {
        // It is the listener's, not that of who told.
        this.failed(e);
      }
    }
  }

  /** Tells it unless it is what it was. */
  tellNew(name: string, value: unknown): void {
    if (JSON.stringify(this.last.get(name)) !== JSON.stringify(value)) this.tell(name, value);
  }
}

/** What changed between two maps: undefined is that it was not there. */
export function changes<V>(was: Map<string, V>, now: Map<string, V>): { key: string; was: V | undefined; now: V | undefined }[] {
  const out: { key: string; was: V | undefined; now: V | undefined }[] = [];
  for (const [key, v] of now) if (was.get(key) !== v) out.push({ key, was: was.get(key), now: v });
  for (const [key, v] of was) if (!now.has(key)) out.push({ key, was: v, now: undefined });
  return out;
}
