// What an editor panel shows while VS Code is being readied.

/** A step under way, as the bridge's codeServer.open reports it. */
export interface EditorStep {
  text: string;
  done: number;
  total: number;
}

/** The share of the step done, 0 to 1; undefined when it moves no bytes or
 * their total is unknown. */
export function stepShare(s: EditorStep | undefined): number | undefined {
  if (!s || !(s.total > 0)) return undefined;
  return Math.min(1, Math.max(0, s.done / s.total));
}

/** The origin of a page the bridge serves an editor at, which is what the
 * desktop lets use the clipboard; undefined for any other page. */
export function editorOrigin(url: string): string | undefined {
  try {
    const u = new URL(url);
    return u.protocol === "http:" && u.hostname === "127.0.0.1" && u.port ? u.origin : undefined;
  } catch {
    return undefined;
  }
}
