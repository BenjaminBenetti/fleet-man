import type { Ref } from "./instance";

export type FileTarget = Ref & { gen: number; containerId?: string };

/** Compact browsers leave room for a preview in the main area. */
export const compactFiles = (width: number) => width > 0 && width <= 445;

/** Render whole rows around the viewport, with a little room to scroll
 * before the next paint. Include the row gap in the height of skipped rows. */
export function fileWindow(count: number, columns: number, stride: number, index: number, height: number) {
  const rows = Math.ceil(count / columns);
  const visible = Math.ceil(height / stride) + 1;
  const row = Math.max(0, Math.min(rows - visible, Math.floor(index / columns)));
  const first = Math.max(0, row - 3);
  const end = Math.min(rows, row + visible + 3);
  return {
    start: first * columns, end: Math.min(count, end * columns),
    before: first * stride, after: (rows - end) * stride,
  };
}

export interface FileEntry {
  name: string;
  kind: "folder" | "file" | "other";
  link?: boolean;
  size: number;
  time: number;
}

export interface Directory {
  workspace: string;
  dir: string;
  entries: FileEntry[];
  skipped?: number;
}

export const inside = (dir: string, name: string) => dir === "/" ? "/" + name : dir + "/" + name;
export const parentOf = (dir: string) => dir.slice(0, dir.lastIndexOf("/")) || "/";
export const basename = (path: string) => path.slice(path.lastIndexOf("/") + 1);

export const workspacePath = (path: string) => typeof path === "string" &&
  path.split("/").every((part) => part !== "" && part !== ".." && part !== "." && !part.includes("\0"));

export function breadcrumbs(dir: string) {
  const parts = [{ name: "/", path: "/" }];
  for (const name of dir.split("/").filter(Boolean)) parts.push({ name, path: inside(parts.at(-1)!.path, name) });
  return parts;
}

export type SortBy = "name" | "size" | "time";
const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

/** Keep folders together even when sorting by descending modification time. */
export function listed(entries: FileEntry[], filter: string, hidden: boolean, sort: SortBy, desc: boolean): FileEntry[] {
  const needle = filter.toLowerCase();
  return entries.filter((f) => (hidden || !f.name.startsWith(".")) && f.name.toLowerCase().includes(needle)).sort((a, b) => {
    const folder = Number(b.kind === "folder") - Number(a.kind === "folder");
    const order = sort === "name" ? 0 : a[sort] - b[sort];
    return folder || (desc ? -1 : 1) * (order || collator.compare(a.name, b.name));
  });
}

/** Selection by name survives a re-sort or a refresh. */
export function selectFiles(entries: FileEntry[], selected: string[], name: string, anchor: string, shift: boolean, toggle: boolean): string[] {
  if (shift) {
    const from = entries.findIndex((f) => f.name === anchor);
    const to = entries.findIndex((f) => f.name === name);
    if (from >= 0 && to >= 0) {
      const range = entries.slice(Math.min(from, to), Math.max(from, to) + 1).map((f) => f.name);
      return toggle ? [...new Set([...selected, ...range])] : range;
    }
  }
  if (!toggle) return [name];
  return selected.includes(name) ? selected.filter((s) => s !== name) : [...selected, name];
}

export const extension = (name: string) => name.includes(".") ? name.split(".").at(-1)!.toLowerCase() : "";

/** Keep short extensions visible when a narrow row has to ellipsize the name. */
export function nameParts(file: FileEntry): [string, string] {
  const { name } = file;
  const dot = name.lastIndexOf(".");
  if (file.kind !== "file" || dot <= 0 || !/^\.[a-z0-9]{1,8}$/i.test(name.slice(dot))) return [name, ""];
  return [name.slice(0, dot), name.slice(dot)];
}

const formats = {
  image: "png apng jpg jpeg jpe jfif gif bmp ico svg webp avif tiff tif heic heif psd tga jp2",
  video: "mp4 m4v mov webm mkv ogv avi mpg mpeg flv wmv",
  audio: "wav wave mp3 ogg oga opus flac aac m4a weba aiff",
  pdf: "pdf",
  font: "ttf otf woff woff2",
  document: "docx xlsx pptx odt odp ods odg epub",
  archive: "zip jar",
  text: "md mdx markdown rst txt text log csv tsv go mod sum work js jsx ts tsx mts cts mjs cjs json jsonl jsonc ndjson html htm xml css scss sass less vue svelte sh bash zsh fish ps1 bat py pyw pyi rs rb java kt kts c cc cpp cxx h hpp cs fs swift m mm php r lua dart scala ex exs erl clj pl sql graphql proto toml yaml yml ini cfg conf properties env gitignore gitattributes dockerignore editorconfig lock diff patch tex ipynb tf hcl gradle nginxconf cmake zig hs vim nix asm srt vtt",
} as const;
export type Format = keyof typeof formats;
const byExtension = new Map(Object.entries(formats).flatMap(([kind, names]) => names.split(" ").map((ext) => [ext, kind as Format] as const)));

export function formatOf(name: string): Format | undefined {
  const format = byExtension.get(extension(name));
  if (format) return format;
  if (/^(readme|license|changelog|makefile|dockerfile|gemfile|procfile|justfile|authors|notice|\.env|\.gitconfig)(\.|$)/i.test(name)) return "text";
}

export function typeLabel(f: FileEntry): string {
  if (f.kind === "folder") return "Folder";
  if (f.kind === "other") return f.link ? "Broken link" : "Special file";
  return extension(f.name).toUpperCase() || "File";
}
