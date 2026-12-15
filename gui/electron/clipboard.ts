// What a file manager puts on the clipboard when files are copied.
import { dirname } from "node:path";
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

const marker = "org.fleet.pending-files";

// Keep a reservation while the bridge downloads the selection. Wayland can
// reject a second clipboard offer with the same input serial, so only publish
// the finished files there. Elsewhere the marker catches clipboard changes
// even while Fleet is in the background.
export class FileClipboard {
  private pending?: string;

  constructor(
    private readonly wayland: boolean,
    private readonly read: (type: string) => Promise<Buffer | undefined>,
    private readonly write: (formats: Record<string, string>) => Promise<void>,
  ) {}

  async reserve(dir: string): Promise<void> {
    this.pending = dir;
    if (!this.wayland) await this.write({ [`electron application/osclipboard;format="${marker}"`]: dir });
  }

  cancel(dir = this.pending) {
    if (this.pending === dir) this.pending = undefined;
  }

  async current() {
    const dir = this.pending;
    if (dir && !this.wayland && (await this.read(marker))?.toString() !== dir) this.cancel(dir);
    return this.pending;
  }

  async publish(paths: string[], focused: boolean): Promise<boolean | "focus"> {
    const dir = dirname(paths[0]!);
    if (await this.current() !== dir) return false;
    // KWin can silently discard a background write. Keep the complete
    // download until the user returns to Fleet to finish the copy.
    if (this.wayland && !focused) return "focus";
    this.cancel(dir);
    await this.write(fileFormats(paths, process.platform === "linux"));
    return true;
  }
}
