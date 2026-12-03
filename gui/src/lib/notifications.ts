// Which workflow notifications are new, and which were read
// (store/notifications.ts keeps them).
import type { WorkflowNotification } from "../api/proto.gen";

/** Those not read yet. */
export function unread(all: WorkflowNotification[], seen: string[]): WorkflowNotification[] {
  const read = new Set(seen);
  return all.filter((n) => !read.has(n.id));
}

/** The ids read once `ids` are too, of those the daemon still tells of: the
 * older ones cannot come back. Unset when nothing changes. */
export function keptSeen(all: WorkflowNotification[], seen: string[], ids: string[]): string[] | undefined {
  const latest = new Set(all.map((n) => n.id));
  const read = new Set(seen.filter((id) => latest.has(id)));
  const before = read.size;
  for (const id of ids) if (latest.has(id)) read.add(id);
  if (read.size === before && read.size === seen.length) return undefined;
  return [...read];
}

/** The notifications new in `next`: none in the first set the daemon tells,
 * which are only the ones from before. */
export function arrived(next: WorkflowNotification[] | undefined, prev: WorkflowNotification[] | undefined): WorkflowNotification[] {
  if (!next || !prev) return [];
  const known = new Set(prev.map((n) => n.id));
  return next.filter((n) => !known.has(n.id));
}

/** Shows newly arrived workflow notifications oldest first. */
export function announce(next: WorkflowNotification[] | undefined, prev: WorkflowNotification[] | undefined, enabled: boolean, open: (w: WorkflowNotification) => void): void {
  if (!enabled) return;
  for (const w of arrived(next, prev).reverse()) {
    const n = new Notification(w.workflow, { body: w.message, tag: w.id });
    n.onclick = () => open(w);
  }
}
