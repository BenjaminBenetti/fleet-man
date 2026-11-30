// The theme in use.
import { usePref, useUI, ui } from "../store/ui";
import { applyTheme, resolveTheme, type ResolvedTheme } from "./resolve";
import { DEFAULT_DARK, DEFAULT_LIGHT, THEMES } from "./themes";
import type { ThemeSpec } from "./types";
import { host } from "../api/host";

const media = window.matchMedia("(prefers-color-scheme: dark)");
const cache = new Map<ThemeSpec, ResolvedTheme>();

export function allThemes(): ThemeSpec[] {
  return [...THEMES, ...ui().prefs.customThemes];
}

export function findTheme(id: string): ThemeSpec | undefined {
  return allThemes().find((t) => t.id === id);
}

function currentSpec(): ThemeSpec {
  const p = ui().prefs;
  const id = p.followSystem ? (media.matches ? p.darkTheme : p.lightTheme) : p.theme;
  return findTheme(id) ?? findTheme(p.followSystem && !media.matches ? DEFAULT_LIGHT : DEFAULT_DARK) ?? THEMES[0]!;
}

export function resolved(spec: ThemeSpec): ResolvedTheme {
  let t = cache.get(spec);
  if (!t) cache.set(spec, (t = resolveTheme(spec)));
  return t;
}

export const currentTheme = (): ResolvedTheme => resolved(currentSpec());

export function useCurrentThemeId(): string {
  usePref("theme");
  usePref("followSystem");
  usePref("lightTheme");
  usePref("darkTheme");
  return currentSpec().id;
}

const documents = new Set<Document>();

/** Keeps a window's document in the current theme. */
export function themeDocument(doc: Document): () => void {
  documents.add(doc);
  dress(doc);
  return () => documents.delete(doc);
}

function dress(doc: Document): void {
  applyTheme(currentTheme(), doc);
  doc.documentElement.dataset["density"] = ui().prefs.density;
}

function refresh(): void {
  for (const doc of documents) {
    if (doc.defaultView) dress(doc);
    else documents.delete(doc);
  }
  const t = currentTheme();
  void host.theme({ dark: t.spec.dark, bg: t.spec.bg });
}

export function startThemes(): void {
  themeDocument(document);
  refresh();
  media.addEventListener("change", refresh);
  useUI.subscribe((s, prev) => {
    if (s.prefs !== prev.prefs) refresh();
  });
}
