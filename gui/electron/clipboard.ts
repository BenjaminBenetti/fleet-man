// What a file manager puts on the clipboard when files are copied.
import { fileURLToPath, pathToFileURL } from "node:url";

/** The formats it may be in, each a list of URLs. */
export const FILE_LISTS = ["text/uri-list", "x-special/gnome-copied-files", "public.file-url"];

/** One list even when the desktop offers it in several formats. */
export function copiedFiles(lists: string[]): string[] {
  const list = lists.find((s) => /^file:\/\//m.test(s)) ?? "";
  return list.split(/[\r\n\0]+/).flatMap((line) => {
    if (!line.startsWith("file://")) return [];
    try {
      const path = fileURLToPath(line.trim());
      return path.includes("\0") ? [] : [path];
    } catch {
      return [];
    }
  });
}

/** File managers may provide an image preview alongside the file list.
 * Only materialize a picture when there is no original to copy. */
export async function fileSelection(lists: string[], picture: () => Promise<string | undefined>) {
  const paths = copiedFiles(lists);
  if (paths.length) return { paths };
  const image = await picture();
  return image ? { paths: [image], temporary: true } : { paths: [] };
}

/** The copied files, when all of them are images. */
export function copiedImages(lists: string[]): string[] {
  const paths = copiedFiles(lists);
  return paths.every((p) => /\.(png|jpe?g|gif|webp)$/i.test(p)) ? paths : [];
}

/** Electron maps text/uri-list to the native file clipboard. Also supply
 * the copy action used by Linux file managers. */
export function fileFormats(paths: string[], linux: boolean): Record<string, string> {
  const urls = paths.map((p) => pathToFileURL(p).href);
  const formats: Record<string, string> = { "text/uri-list": urls.join("\r\n") };
  if (linux) formats['electron application/osclipboard;format="x-special/gnome-copied-files"'] = ["copy", ...urls].join("\n");
  return formats;
}
