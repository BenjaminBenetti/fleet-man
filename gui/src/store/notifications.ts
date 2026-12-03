// The notifications of the workflows' notify stages: the daemon pushes the
// latest ones, and which of them were read is this app's.
import type { WorkflowNotification } from "../api/proto.gen";
import { keptSeen, unread } from "../lib/notifications";
import { data, useData } from "./data";
import { setPrefs, ui, useUI } from "./ui";

const NONE: WorkflowNotification[] = [];

/** The latest notifications, newest first. */
export const useNotifications = (): WorkflowNotification[] => useData((s) => s.notifications ?? NONE);

export function useUnread(): WorkflowNotification[] {
  const all = useNotifications();
  const seen = useUI((s) => s.prefs.seenNotifications);
  return unread(all, seen);
}

/** Marks notifications read. Only those the daemon still tells of are kept:
 * the older ones cannot come back. */
export function markRead(ids: string[]): void {
  const all = data().notifications;
  if (!all) return;
  const next = keptSeen(all, ui().prefs.seenNotifications, ids);
  if (next) setPrefs({ seenNotifications: next });
}

/** Marks a run's notifications read. */
export function markRunRead(run: string): void {
  markRead((data().notifications ?? []).filter((n) => n.runId === run).map((n) => n.id));
}

export function markAllRead(): void {
  markRead((data().notifications ?? []).map((n) => n.id));
}

export { arrived } from "../lib/notifications";
