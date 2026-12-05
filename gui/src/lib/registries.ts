// Plugin registries as the bridge tells of them (internal/gui/plugins), and
// what the window makes of them: where an installed plugin came from, whether
// it has an update, and what a registry's plugin is to this machine.

export type Tone = "neutral" | "success" | "warning" | "danger" | "info";

/** A plugin a registry offers. */
export interface RegistryEntry {
  id: string;
  name: string;
  description?: string;
  version?: string;
  author?: string;
  icon?: string;
  api?: number;
  panes?: { id: string; title: string }[];
  /** "incompatible" is valid but for a newer plugin API; "invalid" cannot be installed. */
  state: "ok" | "incompatible" | "invalid";
  problem?: string;
  files: number;
  size: number;
  tree?: string;
  /** Names exactly what would be installed. */
  content?: string;
}

/** A registry the user added, and what it offered when it was fetched last. */
export interface RegistryView {
  id: string;
  url: string;
  /** The branch it follows; none is the default branch. */
  branch?: string;
  name: string;
  description?: string;
  addedAt: string;
  trusted?: boolean;
  commit?: string;
  trackedBranch?: string;
  fetchedAt?: string;
  /** Why the last fetch failed; newer than fetchedAt. */
  error?: string;
  errorAt?: string;
  fetching: boolean;
  plugins: RegistryEntry[];
}

export type UpdateState = "current" | "available" | "incompatible" | "unversioned" | "older" | "missing" | "invalid" | "unknown" | "removed";

export interface UpdateStatus {
  state: UpdateState;
  version?: string;
  api?: number;
  /** What an update installs: this commit's plugin, with this content. */
  commit?: string;
  content?: string;
  message?: string;
  checkedAt?: string;
  /** Why the last look failed; the state is of the one before. */
  error?: string;
}

/** A plugin installed from a registry. */
export interface InstalledView {
  plugin: string;
  registry: string;
  url: string;
  branch?: string;
  registryName: string;
  trackedBranch: string;
  commit: string;
  content: string;
  version: string;
  api: number;
  installedAt: string;
  previous?: { version: string; commit: string; trash: string };
  local: "clean" | "changed" | "link" | "missing";
  localWhy?: string;
  update: UpdateStatus;
}

export interface RegistrySnapshot {
  registries: RegistryView[];
  installed: Record<string, InstalledView>;
  checking: boolean;
  problem?: string;
}

export const EMPTY: RegistrySnapshot = { registries: [], installed: {}, checking: false };

export const shortCommit = (c: string | undefined): string => (c ?? "").slice(0, 12);

/** What discarding a plugin's local changes would put back; token names it for the discard, once. */
export interface LocalChanges {
  plugin: string;
  registryName: string;
  url: string;
  version: string;
  commit: string;
  content: string;
  why: string;
  token: string;
}

/** Where an installed plugin came from. */
export type Origin =
  | { kind: "local" }
  | { kind: "registry"; registry: string; name: string; url: string; /** It is still one of the user's registries. */ there: boolean };

export function originOf(id: string, snap: RegistrySnapshot): Origin {
  const v = snap.installed[id];
  if (!v) return { kind: "local" };
  return { kind: "registry", registry: v.registry, name: v.registryName || v.url, url: v.url, there: v.update.state !== "removed" };
}

/** What the Plugins page shows of an installed plugin's update. */
export interface UpdateView {
  tone: Tone;
  text: string;
  detail?: string;
  /** "ready" is one click; "blocked" is an update that local changes hold back. */
  update: "ready" | "blocked" | "none";
  /** Its local changes can be discarded: back to the version installed. */
  canDiscard: boolean;
}

export function updateView(v: InstalledView, checking: boolean): UpdateView {
  const u = v.update;
  const there = u.state !== "removed";
  const edited = v.local !== "clean";
  const canDiscard = v.local === "changed" && there;
  const why = v.local === "link" ? `Fleet does not replace it: ${v.localWhy || "it has a link"}.` : edited ? `Edited here: ${v.localWhy || "files changed"}.` : undefined;
  const base = { canDiscard, update: "none" as const };
  if (u.state === "available") {
    const text = `Update available ${v.version} → ${u.version}`;
    if (edited) return { ...base, tone: "warning", text, detail: canDiscard ? `${why} Discard local changes to update.` : why, update: "blocked" };
    return { ...base, tone: "warning", text, detail: u.error ? `Last check failed: ${u.error}` : undefined, update: "ready" };
  }
  const also = (detail?: string) => [detail, why].filter(Boolean).join(" ") || undefined;
  if (u.error) return { ...base, tone: "danger", text: "Could not check for updates", detail: also(u.error) };
  if (checking && there) return { ...base, tone: "neutral", text: "Checking for updates…", detail: why };
  switch (u.state) {
    case "current":
      return edited ? { ...base, tone: "warning", text: "Local changes", detail: why } : { ...base, tone: "success", text: "Up to date" };
    case "incompatible":
      return { ...base, tone: "warning", text: `${u.version} needs a newer Fleet`, detail: also(u.message) };
    case "unversioned":
      return { ...base, tone: "warning", text: "Changed without a new version", detail: also(u.message) };
    case "older":
      return { ...base, tone: "neutral", text: `Registry has older ${u.version}`, detail: why };
    case "missing":
      return { ...base, tone: "warning", text: "No longer in its registry", detail: why };
    case "invalid":
      return { ...base, tone: "danger", text: "Registry version is broken", detail: also(u.message) };
    case "removed":
      return { ...base, tone: "neutral", text: "Registry removed: no updates", detail: why };
    default:
      return { ...base, tone: "neutral", text: "Not checked yet", detail: why };
  }
}

/** What a registry's plugin is to this machine. */
export interface EntryView {
  state: "available" | "installed" | "update" | "edited" | "other-registry" | "local" | "incompatible" | "invalid";
  tone: Tone;
  text: string;
  canInstall: boolean;
}

/**
 * Only a plugin installed from this very registry is installed: one of the
 * same id from another registry, or of the user's own, is not.
 */
export function entryView(e: RegistryEntry, reg: RegistryView, snap: RegistrySnapshot, localIds: ReadonlySet<string>): EntryView {
  const mine = snap.installed[e.id];
  if (mine && mine.registry === reg.id && mine.url === reg.url) {
    // An update over local changes would fail: they are discarded first, on Plugins.
    if (mine.local !== "clean") return { state: "edited", tone: "warning", text: `Installed ${mine.version} · edited`, canInstall: false };
    if (mine.update.state === "available" && mine.update.content === e.content) return { state: "update", tone: "warning", text: `Update ${mine.version} → ${e.version}`, canInstall: false };
    return { state: "installed", tone: "success", text: `Installed ${mine.version}`, canInstall: false };
  }
  if (mine) return { state: "other-registry", tone: "neutral", text: `Installed from ${mine.registryName}`, canInstall: false };
  if (localIds.has(e.id)) return { state: "local", tone: "neutral", text: "Local plugin has this id", canInstall: false };
  if (e.state === "incompatible") return { state: "incompatible", tone: "warning", text: "Needs a newer Fleet", canInstall: false };
  if (e.state === "invalid") return { state: "invalid", tone: "danger", text: "Cannot be installed", canInstall: false };
  return { state: "available", tone: "info", text: "Available", canInstall: true };
}

/** Why an address cannot be a registry's, "" when it may be; the bridge checks it again. */
export function addressProblem(url: string): string {
  const u = url.trim();
  if (!u) return "Enter a Git address";
  if (/\s/.test(u)) return "No spaces";
  if (u.startsWith("-") || u.includes("::")) return "Not a supported Git address";
  if (/^https:\/\/[^/]*@/.test(u)) return "Remove the user name or token: git signs in";
  if (/^http:\/\//.test(u)) return "Use https://";
  if (/^(https|ssh|file):\/\//.test(u) || /^([\w.-]+@)?[\w.-]+:[^:]/.test(u)) return "";
  return "Use https://, ssh://, user@host:path or file:///path";
}

/**
 * Plugins installed from a registry whose folder is there, changed, but that
 * are not listed as plugins (their plugin.json is gone): Settings → Plugins
 * still shows them, to discard the changes.
 */
export function unlisted(installed: Record<string, InstalledView>, listed: ReadonlySet<string>): InstalledView[] {
  return Object.values(installed)
    .filter((v) => !listed.has(v.plugin) && v.local === "changed")
    .sort((a, b) => a.plugin.localeCompare(b.plugin));
}

/** Whether a registry's plugin matches a search: by name, id, description or author, ignoring case. */
export function matchesEntry(e: RegistryEntry, query: string): boolean {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return true;
  const text = [e.name, e.id, e.description, e.author].filter(Boolean).join(" ").toLowerCase();
  return words.every((w) => text.includes(w));
}
