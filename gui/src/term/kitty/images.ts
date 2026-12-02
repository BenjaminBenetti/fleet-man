// The images of a terminal, kept by the Kitty graphics commands its programs
// send. Only what Unicode placeholders show is drawn: a placement at the
// cursor goes where the cursor of tmux happens to be, not where the program
// drew, so programs in tmux (Codex) use virtual placements.
// https://sw.kovidgoyal.net/kitty/graphics-protocol/

/** An image's pixels, ready to draw. */
export interface Picture {
  source: CanvasImageSource;
  width: number;
  height: number;
  close(): void;
}

/** What kind of pixels a transmission carries. */
export interface Format {
  /** 100 PNG, 32 RGBA, 24 RGB. */
  f: number;
  /** The width and height of RGB(A) pixels. */
  s: number;
  v: number;
  /** zlib compressed. */
  z: boolean;
}

export type Decode = (bytes: Uint8Array, format: Format) => Promise<Picture>;

/** A virtual placement: the cells the image is fit into. 0 is as many as its
 * size takes. */
export interface Placement {
  cols: number;
  rows: number;
}

export interface Image {
  id: number;
  picture?: Picture;
  placements: Map<number, Placement>;
  /** Bumped by each transmission: a decode that finishes late is dropped. */
  gen: number;
}

const MAX_IMAGES = 128;
/** Pixels kept, as RGBA bytes. */
const MAX_BYTES = 256 << 20;
/** A transmission's base64, all chunks together. */
const MAX_PAYLOAD = 48 << 20;
const MAX_SIDE = 10000;

type Keys = Map<string, string>;

export function parseCommand(body: string): { keys: Keys; payload: string } | undefined {
  if (body[0] !== "G") return undefined;
  const semi = body.indexOf(";");
  const control = body.slice(1, semi < 0 ? undefined : semi);
  const keys: Keys = new Map();
  for (const kv of control.split(",")) {
    const eq = kv.indexOf("=");
    if (eq > 0) keys.set(kv.slice(0, eq), kv.slice(eq + 1));
  }
  return { keys, payload: semi < 0 ? "" : body.slice(semi + 1) };
}

const num = (keys: Keys, k: string): number => {
  const n = Number(keys.get(k) ?? 0);
  return Number.isFinite(n) && n >= 0 ? Math.floor(n) : 0;
};

export class KittyImages {
  private images = new Map<number, Image>();
  /** A transmission whose chunks are still coming. */
  private loading?: { keys: Keys; parts: string[]; size: number; dropped: boolean };
  private bytes = 0;

  constructor(
    private readonly decode: Decode,
    private readonly changed: () => void,
  ) {}

  get size(): number {
    return this.images.size;
  }

  get(id: number): Image | undefined {
    return this.images.get(id);
  }

  /** Any of an image's virtual placements: a placeholder may name none. */
  placement(img: Image): Placement | undefined {
    let last: Placement | undefined;
    for (const p of img.placements.values()) last = p;
    return last;
  }

  /** Runs a command: the text of an APC G string. */
  command(body: string): void {
    const cmd = parseCommand(body);
    if (!cmd) return;
    const { keys, payload } = cmd;
    // The chunks after the first carry only m (and q).
    if (this.loading && !keys.has("a") && !keys.has("i")) {
      const l = this.loading;
      l.size += payload.length;
      if (l.size > MAX_PAYLOAD) l.dropped = true;
      else l.parts.push(payload);
      if (keys.get("m") !== "1") {
        this.loading = undefined;
        if (!l.dropped) this.transmitted(l.keys, l.parts.join(""));
      }
      return;
    }
    this.loading = undefined;
    const a = keys.get("a") ?? "t";
    if (a === "t" || a === "T") {
      // Data from a file, a temporary file or shared memory would be read on
      // this machine, not the program's: only data in the command is taken.
      if ((keys.get("t") ?? "d") !== "d") return;
      if (keys.get("m") === "1") {
        this.loading = { keys, parts: [payload], size: payload.length, dropped: payload.length > MAX_PAYLOAD };
        return;
      }
      this.transmitted(keys, payload);
    } else if (a === "p") {
      const img = this.images.get(num(keys, "i"));
      if (img && keys.get("U") === "1") {
        img.placements.set(num(keys, "p"), { cols: num(keys, "c"), rows: num(keys, "r") });
        this.changed();
      }
    } else if (a === "d") {
      this.delete(keys);
    }
  }

  clear(): void {
    for (const img of this.images.values()) img.picture?.close();
    this.images.clear();
    this.loading = undefined;
    this.bytes = 0;
    this.changed();
  }

  private transmitted(keys: Keys, base64: string): void {
    const id = num(keys, "i");
    // An image is shown by its id: one without (an image number's) is not.
    if (!id) return;
    const format: Format = { f: num(keys, "f") || 32, s: num(keys, "s"), v: num(keys, "v"), z: keys.get("o") === "z" };
    if (format.f !== 100 && (format.f !== 32 && format.f !== 24 || !format.s || !format.v || format.s > MAX_SIDE || format.v > MAX_SIDE)) return;
    let bytes: Uint8Array;
    try {
      bytes = Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
    } catch {
      return;
    }
    const old = this.images.get(id);
    if (old) this.forget(old);
    const img: Image = { id, placements: new Map(), gen: (old?.gen ?? 0) + 1 };
    this.images.set(id, img);
    if (keys.get("a") === "T" && keys.get("U") === "1") img.placements.set(num(keys, "p"), { cols: num(keys, "c"), rows: num(keys, "r") });
    const gen = img.gen;
    this.decode(bytes, format).then(
      (picture) => {
        if (this.images.get(id) !== img || img.gen !== gen || picture.width > MAX_SIDE || picture.height > MAX_SIDE) return picture.close();
        img.picture = picture;
        this.bytes += picture.width * picture.height * 4;
        this.evict();
        this.changed();
      },
      () => undefined,
    );
    this.evict();
  }

  /** Deletes what a=d names. Only i/I and r/R reach virtual placements. */
  private delete(keys: Keys): void {
    const d = keys.get("d") ?? "a";
    const lower = d.toLowerCase();
    let ids: number[] = [];
    if (lower === "i") ids = [num(keys, "i")];
    else if (lower === "r") {
      const [x, y] = [num(keys, "x"), num(keys, "y")];
      ids = [...this.images.keys()].filter((id) => id >= x && id <= y);
    } else return;
    const free = d !== lower;
    const p = lower === "i" && keys.has("p") ? num(keys, "p") : undefined;
    for (const id of ids) {
      const img = this.images.get(id);
      if (!img) continue;
      if (p !== undefined) img.placements.delete(p);
      else img.placements.clear();
      if (free && !img.placements.size) {
        this.forget(img);
        this.images.delete(id);
      }
    }
    this.changed();
  }

  private forget(img: Image): void {
    if (img.picture) this.bytes -= img.picture.width * img.picture.height * 4;
    img.picture?.close();
    img.picture = undefined;
  }

  /** Drops the oldest images past the limits. */
  private evict(): void {
    for (const [id, img] of this.images) {
      if (this.images.size <= MAX_IMAGES && this.bytes <= MAX_BYTES) return;
      this.forget(img);
      this.images.delete(id);
    }
  }
}
