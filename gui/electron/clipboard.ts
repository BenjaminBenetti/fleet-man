// What a file manager puts on the clipboard when files are copied.
import { fileURLToPath } from "node:url";

/** The formats it may be in, each a list of URLs. */
export const FILE_LISTS = ["text/uri-list", "x-special/gnome-copied-files", "public.file-url"];

/** The copied files, when all of them are images. */
export function copiedImages(lists: string[]): string[] {
  const list = lists.find((s) => /^file:\/\//m.test(s)) ?? "";
  const paths = list.split(/[\r\n\0]+/).flatMap((line) => {
    if (!line.startsWith("file://")) return [];
    try {
      return [fileURLToPath(line.trim())];
    } catch {
      return [];
    }
  });
  return paths.every((p) => /\.(png|jpe?g|gif|webp)$/i.test(p)) ? paths : [];
}
