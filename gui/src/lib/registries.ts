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
  /** One click updates it. */
  canUpdate: boolean;
}

export function updateView(v: InstalledView, checking: boolean): UpdateView {
  const u = v.update;
  const to = u.version ? `${v.version} → ${u.version}` : "";
  if (u.state === "available") {
    if (v.local !== "clean") return { tone: "warning", text: `Update available ${to}`, detail: `Not updated: ${v.localWhy || "it changed here"} since it was installed. Delete it and install it again to take the new version, or keep it as it is.`, canUpdate: false };
    return { tone: "warning", text: `Update available ${to}`, detail: u.error ? `The last check failed (${u.error}); this update is of the one before.` : undefined, canUpdate: true };
  }
  if (u.error) return { tone: "danger", text: "Could not check for updates", detail: u.error, canUpdate: false };
  if (checking && u.state !== "removed") return { tone: "neutral", text: "Checking for updates…", canUpdate: false };
  switch (u.state) {
    case "current":
      return { tone: "success", text: "Up to date", canUpdate: false };
    case "incompatible":
      return { tone: "warning", text: `${u.version} needs a newer Fleet`, detail: u.message, canUpdate: false };
    case "unversioned":
      return { tone: "warning", text: "Changed without a new version", detail: u.message, canUpdate: false };
    case "older":
      return { tone: "neutral", text: `Registry has an older version (${u.version})`, detail: u.message, canUpdate: false };
    case "missing":
      return { tone: "warning", text: "No longer in its registry", detail: u.message, canUpdate: false };
    case "invalid":
      return { tone: "danger", text: "Its registry's version is broken", detail: u.message, canUpdate: false };
    case "removed":
      return { tone: "neutral", text: "Registry removed: no updates", detail: u.message, canUpdate: false };
    default:
      return { tone: "neutral", text: "Not checked yet", detail: u.message, canUpdate: false };
  }
}

/** What a registry's plugin is to this machine. */
export interface EntryView {
  state: "available" | "installed" | "update" | "other-registry" | "local" | "incompatible" | "invalid";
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
    if (mine.update.state === "available" && mine.update.content === e.content) return { state: "update", tone: "warning", text: `Installed ${mine.version} · update ${e.version}`, canInstall: false };
    return { state: "installed", tone: "success", text: `Installed ${mine.version}`, canInstall: false };
  }
  if (mine) return { state: "other-registry", tone: "neutral", text: `A plugin "${e.id}" is installed from ${mine.registryName}`, canInstall: false };
  if (localIds.has(e.id)) return { state: "local", tone: "neutral", text: `A plugin "${e.id}" of your own is installed`, canInstall: false };
  if (e.state === "incompatible") return { state: "incompatible", tone: "warning", text: "Needs a newer Fleet", canInstall: false };
  if (e.state === "invalid") return { state: "invalid", tone: "danger", text: "Cannot be installed", canInstall: false };
  return { state: "available", tone: "info", text: "Available", canInstall: true };
}

/** Why an address cannot be a registry's, "" when it may be; the bridge checks it again. */
export function addressProblem(url: string): string {
  const u = url.trim();
  if (!u) return "Enter the repository's Git address";
  if (/\s/.test(u)) return "An address has no spaces";
  if (u.startsWith("-") || u.includes("::")) return "Not a Git address Fleet takes";
  if (/^https:\/\/[^/]*@/.test(u)) return "Leave the user name or token out: git's credential helper signs in";
  if (/^http:\/\//.test(u)) return "Use https://";
  if (/^(https|ssh|file):\/\//.test(u) || /^([\w.-]+@)?[\w.-]+:[^:]/.test(u)) return "";
  return "Use https://…, ssh://…, user@host:path or file:///path";
}
