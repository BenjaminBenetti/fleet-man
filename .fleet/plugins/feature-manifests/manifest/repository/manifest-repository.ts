// Where manifests are kept: their metadata in one small `manifests` key, each
// document in a key of its own (`body:<id>`), so typing in one manifest does
// not rewrite every other one.
import { useMemo } from "react";
import { useStored } from "fleet";
import { nameOf, newId, templateFor, withRun, type ManifestMeta, type RunRef } from "../model/manifest";

// ===========================================
// Interfaces
// ===========================================

/** The library of manifests, as components read and change it. */
export interface ManifestLibrary {
  /** Every manifest, newest created first; ties by name. */
  readonly all: ManifestMeta[];
  /** The manifest with this id, if there is one. */
  get(id: string): ManifestMeta | undefined;
  /** Adds a manifest to a fleet and returns it. Its document starts from the template. */
  create(fleet: string, name: string): ManifestMeta;
  /** Moves a manifest to another fleet: it then reconciles with that fleet's workflow. */
  move(id: string, fleet: string): void;
  /** Removes a manifest's metadata; its document is removed by {@link useManifestBody}'s setter. */
  remove(id: string): void;
  /** Records that a manifest's document changed: its name and its time. */
  touch(id: string, body: string): void;
  /** Records a reconcile in a manifest's history. */
  recordRun(id: string, run: RunRef): void;
}

// ===========================================
// Constants
// ===========================================

const META_KEY = "manifests";

/**
 * The store key of a manifest's document.
 * @param id The manifest's id.
 * @returns `body:<id>`.
 */
const bodyKey = (id: string) => `body:${id}`;

// ===========================================
// Hooks
// ===========================================

/**
 * The library of manifests, kept between runs and shared by the plugin's panes.
 * @returns The {@link ManifestLibrary} over the stored metadata.
 */
export function useManifestLibrary(): ManifestLibrary {
  const [map, setMap] = useStored<Record<string, ManifestMeta>>(META_KEY, {});
  return useMemo<ManifestLibrary>(() => {
    const update = (id: string, fn: (m: ManifestMeta) => ManifestMeta) =>
      setMap((was) => (was[id] ? { ...was, [id]: fn(was[id]) } : was));
    return {
      // ISO timestamps sort as strings; the newest manifest comes first.
      all: Object.values(map).sort((a, b) => b.created.localeCompare(a.created) || a.name.localeCompare(b.name)),
      get: (id) => map[id],
      create: (fleet, name) => {
        const now = new Date().toISOString();
        const meta: ManifestMeta = { id: newId(), fleet, name: name.trim(), created: now, updated: now, runs: [] };
        setMap((was) => ({ ...was, [meta.id]: meta }));
        return meta;
      },
      move: (id, fleet) => update(id, (m) => ({ ...m, fleet, updated: new Date().toISOString() })),
      remove: (id) =>
        setMap((was) => {
          const { [id]: _, ...rest } = was;
          return rest;
        }),
      touch: (id, body) => update(id, (m) => ({ ...m, name: nameOf(body), updated: new Date().toISOString() })),
      recordRun: (id, run) => update(id, (m) => withRun(m, run)),
    };
    // setMap reads the store's latest value itself, so only `map` matters.
  }, [map]);
}

/**
 * A manifest's Markdown document and its setter.
 * @param meta The manifest.
 * @returns The document (the template while it was never edited) and a
 *   setter, which removes it when given undefined.
 */
export function useManifestBody(meta: ManifestMeta): [string, (body: string | undefined) => void] {
  const [body, setBody] = useStored<string | undefined>(bodyKey(meta.id), undefined);
  return [body ?? templateFor(meta.name), (next) => setBody(next)];
}
