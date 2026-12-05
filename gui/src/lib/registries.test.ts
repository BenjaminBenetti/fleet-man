import { describe, expect, it } from "vitest";
import { addressProblem, entryView, matchesEntry, originOf, unlisted, updateView, type InstalledView, type RegistryEntry, type RegistrySnapshot, type RegistryView } from "./registries";

const regA: RegistryView = { id: "aaa", url: "https://example.com/a.git", name: "Team", addedAt: "", fetching: false, plugins: [] };
const regB: RegistryView = { ...regA, id: "bbb", url: "https://example.com/b.git" };
const entry = (over: Partial<RegistryEntry> = {}): RegistryEntry => ({ id: "shared", name: "Shared", version: "1.1.0", state: "ok", files: 2, size: 10, content: "c2", ...over });
const installed = (over: Partial<InstalledView> = {}): InstalledView => ({
  plugin: "shared", registry: "aaa", url: regA.url, registryName: "Team", trackedBranch: "main", commit: "c", content: "c1", version: "1.0.0", api: 1, installedAt: "", local: "clean",
  update: { state: "current" }, ...over,
});
const snap = (inst: Record<string, InstalledView> = {}): RegistrySnapshot => ({ registries: [regA, regB], installed: inst, checking: false });

describe("origin", () => {
  it("is local unless installed from a registry, which is named even when removed", () => {
    expect(originOf("mine", snap())).toEqual({ kind: "local" });
    expect(originOf("shared", snap({ shared: installed() }))).toMatchObject({ kind: "registry", registry: "aaa", name: "Team", there: true });
    expect(originOf("shared", snap({ shared: installed({ update: { state: "removed" } }) }))).toMatchObject({ name: "Team", there: false });
  });
});

describe("update", () => {
  it("offers one click only for a clean install with an update", () => {
    const v = updateView(installed({ update: { state: "available", version: "1.1.0", commit: "x", content: "c2" } }), false);
    expect(v).toMatchObject({ update: "ready", canDiscard: false, text: "Update available 1.0.0 → 1.1.0" });
    const edited = updateView(installed({ local: "changed", localWhy: "index.tsx was changed", update: { state: "available", version: "1.1.0" } }), false);
    expect(edited).toMatchObject({ update: "blocked", canDiscard: true });
    expect(edited.detail).toContain("index.tsx was changed");
    expect(edited.detail).toContain("Discard local changes");
    const link = updateView(installed({ local: "link", localWhy: "lib is a link", update: { state: "available", version: "1.1.0" } }), false);
    expect(link).toMatchObject({ update: "blocked", canDiscard: false });
    expect(link.detail).toBe("Fleet does not replace it: lib is a link.");
  });
  it("offers to discard local changes even without an update, but not of a removed registry", () => {
    expect(updateView(installed({ local: "changed", localWhy: "x was added" }), false)).toMatchObject({ text: "Local changes", canDiscard: true, update: "none" });
    expect(updateView(installed({ local: "changed", update: { state: "removed" } }), false).canDiscard).toBe(false);
  });
  it("never calls a failed check up to date", () => {
    const v = updateView(installed({ update: { state: "current", error: "git fetch: could not resolve host" } }), false);
    expect(v.text).not.toMatch(/up to date/i);
    expect(v.tone).toBe("danger");
    expect(updateView(installed(), true).text).toBe("Checking for updates…");
    expect(updateView(installed(), false).text).toBe("Up to date");
  });
  it("tells why there is no update", () => {
    for (const state of ["incompatible", "unversioned", "older", "missing", "invalid", "removed", "unknown"] as const) {
      expect(updateView(installed({ update: { state, version: "2.0.0" } }), false).update).toBe("none");
    }
  });
});

describe("a registry's plugin", () => {
  const locals = new Set<string>(["shared", "mine"]);
  it("is installed only when installed from this registry", () => {
    const s = snap({ shared: installed() });
    expect(entryView(entry(), regA, s, locals).state).toBe("installed");
    expect(entryView(entry(), regB, s, locals)).toMatchObject({ state: "other-registry", canInstall: false });
    expect(entryView(entry({ id: "mine" }), regA, s, locals)).toMatchObject({ state: "local", canInstall: false });
    expect(entryView(entry({ id: "new" }), regA, s, locals)).toMatchObject({ state: "available", canInstall: true });
  });
  it("shows an update of what is installed, and not of another registry's", () => {
    const s = snap({ shared: installed({ update: { state: "available", version: "1.1.0", content: "c2" } }) });
    expect(entryView(entry(), regA, s, locals).state).toBe("update");
    expect(entryView(entry(), { ...regA, url: "https://elsewhere/a.git" }, s, locals).state).toBe("other-registry");
  });
  it("offers no update over local changes", () => {
    const s = snap({ shared: installed({ local: "changed", update: { state: "available", version: "1.1.0", content: "c2" } }) });
    expect(entryView(entry(), regA, s, locals)).toMatchObject({ state: "edited", canInstall: false });
  });
  it("cannot install what is incompatible or invalid", () => {
    expect(entryView(entry({ id: "x", state: "incompatible" }), regA, snap(), locals).canInstall).toBe(false);
    expect(entryView(entry({ id: "x", state: "invalid" }), regA, snap(), locals).canInstall).toBe(false);
  });
});

describe("address", () => {
  it("takes Git addresses and refuses secrets and helpers", () => {
    for (const ok of ["https://git.example.com/t/p.git", "git@example.com:t/p.git", "ssh://git@example.com/p", "file:///srv/reg"]) expect(addressProblem(ok)).toBe("");
    for (const bad of ["", "https://tok@example.com/x", "http://example.com/x", "ext::sh -c id", "-oProxy", "a b", "just-words"]) expect(addressProblem(bad)).not.toBe("");
  });
});

describe("search", () => {
  const e = entry({ id: "deploy-board", name: "Deploy Board", description: "Release status", author: "Platform Team" });
  it("matches name, id, description and author, ignoring case and spaces", () => {
    for (const q of ["", "  ", "deploy", "BOARD", "deploy-board", "release", "platform team", " Deploy  status "]) expect(matchesEntry(e, q)).toBe(true);
    for (const q of ["hello", "deploy hello", "teams"]) expect(matchesEntry(e, q)).toBe(false);
  });
});

describe("unlisted", () => {
  it("shows a changed registry plugin the scan no longer lists, and nothing else", () => {
    const all = { gone: installed({ plugin: "gone", local: "changed", localWhy: "plugin.json was removed" }), fine: installed({ plugin: "fine" }), linked: installed({ plugin: "linked", local: "link" }), shown: installed({ plugin: "shown", local: "changed" }) };
    expect(unlisted(all, new Set(["shown"])).map((v) => v.plugin)).toEqual(["gone"]);
  });
});
