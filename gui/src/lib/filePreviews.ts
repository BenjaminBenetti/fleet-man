import { bridge, type Stream } from "../api/client";
import { extension, formatOf, inside, type FileEntry, type FileTarget, type Format } from "./files";

const MiB = 1 << 20;
const MAX = 16 * MiB; // maxFilePreview in the bridge
const SMALL = 4096;

export type Preview = { image: string } | { text: string } | { wave: number[] } | { media: Blob; kind: "audio" | "video" };

/** Ask for a still for formats Electron cannot decode and media that
 * would otherwise require downloading a large file for one small tile. */
function needsPoster(file: FileEntry, full: boolean): boolean {
  if (/\.(tiff?|heic|heif|psd|tga|jp2)$/i.test(file.name)) return true;
  const kind = formatOf(file.name);
  return !full && ((kind === "image" && file.size > 4 * MiB) ||
    (kind === "video" && (file.size > 4 * MiB || /\.(mov|mkv|avi|mpg|mpeg|flv|wmv)$/i.test(file.name))));
}

export function readLimit(file: FileEntry, full: boolean): number {
  if (file.kind !== "file" || !file.size) return 0;
  const format = formatOf(file.name);
  if (!format) return 0;
  if (format === "text") return full ? 256 * 1024 : SMALL;
  // The directory entry for a link has the size of its path, not its target.
  if (file.link) return full ? MAX : 4 * MiB;
  if (needsPoster(file, full)) return format === "image" && file.size <= MAX ? Math.max(file.size, 512 * 1024) : 4 * MiB;
  if (format === "audio" && !full) return Math.min(file.size, MiB);
  if (format === "video" && !full) return Math.min(file.size, 4 * MiB);
  return file.size > MAX ? 0 : file.size;
}

type Request = {
  file: FileEntry;
  full: boolean;
  receive: (result?: Preview) => void;
  cancelled?: boolean;
};

/** One queue for a directory. Batch short text samples and small media so
 * opening a folder doesn't start a separate devcontainer exec for each file. */
export class Previews {
  private waiting: Request[] = [];
  private active = new Map<Request[], Stream>();
  private thumbs = new Map<FileEntry, Preview>();
  private timer?: ReturnType<typeof setTimeout>;
  // Let fast navigation settle before starting the first screen of
  // thumbnail execs. A preview the user opens always takes priority.
  private readonly thumbnailsAt = performance.now() + 150;

  constructor(private target: FileTarget, private dir: string) {}

  load(file: FileEntry, full: boolean, receive: Request["receive"]): () => void {
    const thumbnail = !full && this.thumbs.get(file);
    if (thumbnail) {
      receive(thumbnail);
      return () => {};
    }
    const req = { file, full, receive, cancelled: false };
    if (full) this.waiting.unshift(req);
    else this.waiting.push(req);
    if (full && this.timer !== undefined) {
      clearTimeout(this.timer);
      this.timer = undefined;
    }
    this.timer ??= setTimeout(() => this.pump(), full ? 0 : Math.max(0, this.thumbnailsAt - performance.now()));
    return () => {
      req.cancelled = true;
      for (const [batch, stream] of this.active) if (batch.every((r) => r.cancelled)) stream.cancel();
    };
  }

  private pump(): void {
    this.timer = undefined;
    this.waiting = this.waiting.filter((r) => !r.cancelled);
    while (this.active.size < 3 && this.waiting.length) {
      const first = this.waiting.shift()!;
      let limit = readLimit(first.file, first.full);
      if (!limit) {
        first.receive();
        continue;
      }
      const batch = [first];
      const kind = batchKind(first.file);
      if (!first.full && limit <= 512 * 1024 && !needsPoster(first.file, false)) {
        this.waiting = this.waiting.filter((r) => {
          if (r.full || batch.length >= 24 || batchKind(r.file) !== kind || needsPoster(r.file, false)) return true;
          const size = readLimit(r.file, false);
          if (!size || size > 512 * 1024) return true;
          limit = Math.max(limit, size);
          batch.push(r);
          return false;
        });
      }
      const paths = batch.map(({ file }) => inside(this.dir, file.name));
      const params = { ...this.target, paths, limit, document: kind === "document", poster: needsPoster(first.file, first.full) };
      const data: Uint8Array[] = [];
      const stream = bridge().stream("files.read", params, { data: (bytes) => data.push(bytes) });
      this.active.set(batch, stream);
      void stream.done.catch(() => undefined).then(async () => {
        for (const [i, req] of batch.entries()) {
          if (req.cancelled) continue;
          const bytes = data[i];
          const result = bytes?.length ? await render(req.file.name, bytes, req.full).catch(() => undefined) : undefined;
          if (req.cancelled) continue;
          if (!req.full && result) {
            if (this.thumbs.size >= 96) this.thumbs.delete(this.thumbs.keys().next().value!);
            this.thumbs.set(req.file, result);
          }
          req.receive(result);
        }
      }).finally(() => {
        this.active.delete(batch);
        this.pump();
      });
    }
  }
}

function batchKind(file: FileEntry) {
  const kind = formatOf(file.name);
  if (kind === "document" || kind === "archive") return "document";
  return kind === "text" ? "text" : "media";
}

async function render(name: string, data: Uint8Array, full: boolean): Promise<Preview | undefined> {
  let format = formatOf(name)!;
  if (format === "video" && data[0] === 0x89 && data[1] === 0x50) format = "image";
  // The bridge extracts either an embedded JPEG/PNG or plain text.
  if (format === "document") format = data[0] === 0xff || data[0] === 0x89 ? "image" : "text";
  if (format === "text" || format === "archive") {
    if (!data.includes(0)) return { text: new TextDecoder().decode(data) };
    return undefined;
  }
  const max = full ? 1800 : 320;
  if (format === "pdf") return { image: await pdfPage(data, max) };
  if (format === "font") return { image: await specimen(data) };
  const blob = new Blob([data as BlobPart], { type: format === "image" && data[0] === 0x89 ? "image/png" : mime(format, extension(name)) });
  if (full && (format === "audio" || format === "video")) return { media: blob, kind: format };
  if (format === "audio") return { wave: await waveform(blob) };
  const url = URL.createObjectURL(blob);
  try {
    const img = new Image();
    if (format === "video") return { image: await poster(url) };
    img.src = url;
    await img.decode();
    return { image: scaled(img, img.naturalWidth, img.naturalHeight, max) };
  } finally {
    URL.revokeObjectURL(url);
  }
}

function mime(kind: Format, ext: string): string {
  const known: Record<string, string> = { svg: "image/svg+xml", jpg: "image/jpeg", mp3: "audio/mpeg", m4a: "audio/mp4", ogv: "video/ogg", m4v: "video/mp4", mov: "video/quicktime" };
  return known[ext] ?? kind + "/" + ext;
}

function scaled(source: CanvasImageSource, width: number, height: number, max: number): string {
  if (!width || !height) throw new Error("No image");
  const scale = Math.min(1, max / Math.max(width, height));
  const canvas = document.createElement("canvas");
  canvas.width = Math.max(1, Math.round(width * scale));
  canvas.height = Math.max(1, Math.round(height * scale));
  canvas.getContext("2d")!.drawImage(source, 0, 0, canvas.width, canvas.height);
  return canvas.toDataURL("image/webp", 0.9);
}

/** Only load PDF.js for a PDF. No embedded actions, remote resources or frames. */
async function pdfPage(data: Uint8Array, max: number): Promise<string> {
  const { getDocument, GlobalWorkerOptions } = await import("pdfjs-dist");
  GlobalWorkerOptions.workerSrc = new URL("pdfjs-dist/build/pdf.worker.min.mjs", import.meta.url).href;
  const task = getDocument({ data: data.slice(), useWasm: false, useWorkerFetch: false, maxImageSize: 16 * MiB });
  try {
    const page = await (await task.promise).getPage(1);
    const { width, height } = page.getViewport({ scale: 1 });
    const viewport = page.getViewport({ scale: max / Math.max(width, height) });
    const canvas = document.createElement("canvas");
    canvas.width = viewport.width;
    canvas.height = viewport.height;
    await page.render({ canvas, viewport }).promise;
    return canvas.toDataURL("image/webp", 0.94);
  } finally {
    await task.destroy();
  }
}

async function poster(url: string): Promise<string> {
  const video = document.createElement("video");
  video.muted = true;
  try {
    await new Promise<void>((resolve, reject) => {
      const timer = setTimeout(reject, 5000);
      video.onerror = () => { clearTimeout(timer); reject(); };
      // loadeddata can precede the first drawable frame in Chromium.
      video.requestVideoFrameCallback(() => { clearTimeout(timer); resolve(); });
      video.src = url;
    });
    return scaled(video, video.videoWidth, video.videoHeight, 320);
  } finally {
    video.removeAttribute("src");
    video.load();
  }
}

async function waveform(blob: Blob): Promise<number[]> {
  const ctx = new OfflineAudioContext(1, 1, 8000);
  const buffer = await ctx.decodeAudioData(await blob.arrayBuffer());
  const channel = buffer.getChannelData(0);
  const peaks = Array.from({ length: 48 }, (_, i) => {
    let peak = 0;
    for (let j = Math.floor(i * channel.length / 48); j < (i + 1) * channel.length / 48; j++) peak = Math.max(peak, Math.abs(channel[j]!));
    return peak;
  });
  const loudest = Math.max(0.01, ...peaks);
  return peaks.map((p) => p / loudest);
}

async function specimen(data: Uint8Array): Promise<string> {
  const font = await new FontFace("sample" + crypto.randomUUID(), data.slice()).load();
  document.fonts.add(font);
  try {
    const canvas = document.createElement("canvas");
    canvas.width = 320;
    canvas.height = 210;
    const g = canvas.getContext("2d")!;
    g.fillStyle = "#faf8f4";
    g.fillRect(0, 0, 320, 210);
    g.fillStyle = "#242224";
    g.font = "136px " + font.family;
    g.textAlign = "center";
    g.fillText("Aa", 160, 149);
    return canvas.toDataURL();
  } finally {
    document.fonts.delete(font);
  }
}
