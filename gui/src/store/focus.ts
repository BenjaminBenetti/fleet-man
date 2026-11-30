// What a panel is to show once it opens.
import { create } from "zustand";

interface Focus {
  /** The cluster connection whose editor opens, and the field to focus. */
  cluster?: { id: string; field: string; at: number };
}

export const useFocus = create<Focus>(() => ({}));

export function focusCluster(id: string, field = ""): void {
  useFocus.setState({ cluster: { id, field, at: Date.now() } });
}
