// A form over a stored item that others may change while it is open: each
// field is the user's once they change it, and the daemon's until then.

export interface ItemState<T> {
  /** What the form shows. */
  value: T;
  /** What it showed when it was loaded or last saved: the user's own changes
   * are the fields that differ. */
  clean: T;
  /** The item as the daemon has it, which may spell a value differently. */
  base?: T;
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

const keys = <T extends object>(v: T) => Object.keys(v) as (keyof T)[];

export function changedFields<T extends object>(s: ItemState<T>): (keyof T)[] {
  return keys(s.value).filter((k) => !same(s.value[k], s.clean[k]));
}

/** What to save: every field the daemon does not have as the form does. */
export function patchOf<T extends object>(s: ItemState<T>, without: (keyof T)[] = []): Partial<T> {
  const out: Partial<T> = {};
  for (const k of keys(s.value)) if (!without.includes(k) && !same(s.value[k], s.base?.[k])) out[k] = s.value[k];
  return out;
}

const empty = (v: unknown) => v === "" || v === false || v === 0 || (Array.isArray(v) && !v.length);

/** Takes the item the daemon pushed. */
export function adopt<T extends object>(s: ItemState<T>, stored: T, load: (v: T) => T = (v) => v, keep: (k: keyof T) => boolean = () => false): ItemState<T> {
  const mine = new Set(changedFields(s));
  const shown = load(stored);
  const next: ItemState<T> = { value: { ...s.value }, clean: { ...s.clean }, base: { ...(s.base ?? stored) } };
  for (const k of keys(stored)) {
    if (same(stored[k], s.base?.[k])) continue;
    next.base![k] = stored[k];
    if (mine.has(k) || keep(k)) continue;
    next.value[k] = shown[k];
    next.clean[k] = shown[k];
  }
  return next;
}

/** Takes the answer of a save that sent these fields. The form keeps showing
 * what was typed, not how the daemon spells it, and what the daemon dropped:
 * it keeps the fields of one type and filter only. */
export function acknowledge<T extends object>(s: ItemState<T>, sent: Partial<T>, stored: T | undefined, load?: (v: T) => T): ItemState<T> {
  const saved: ItemState<T> = { ...s, clean: { ...s.clean, ...sent } };
  if (!stored) return { ...saved, base: { ...s.base, ...sent } as T };
  return adopt(saved, stored, load, (k) => k in sent || empty(stored[k]));
}
