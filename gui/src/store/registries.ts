// Plugin registries: what the bridge pushes of them (internal/gui/plugins).
import { create } from "zustand";
import { bridge } from "../api/client";
import { EMPTY, type RegistrySnapshot } from "../lib/registries";

interface Registries {
  ready: boolean;
  snap: RegistrySnapshot;
  /** The registry whose plugins Settings → Plugin Registries shows. */
  open?: string;
}

export const useRegistries = create<Registries>(() => ({ ready: false, snap: EMPTY }));

/** Follows the registries, and what was installed of them. */
export function startRegistries(): void {
  bridge().on<RegistrySnapshot>("registries", (snap) => useRegistries.setState({ ready: true, snap }));
}

/** Asks for the registries when nothing was pushed yet. */
export function loadRegistries(): void {
  if (useRegistries.getState().ready) return;
  bridge()
    .call<RegistrySnapshot>("registries.get")
    .then((snap) => useRegistries.getState().ready || useRegistries.setState({ ready: true, snap }))
    .catch(() => undefined);
}

/**
 * Has the bridge look for updates now, in the background; what it finds is
 * pushed. It never installs one.
 */
export function checkForUpdates(): void {
  bridge().call("registries.check").catch(() => undefined);
}
