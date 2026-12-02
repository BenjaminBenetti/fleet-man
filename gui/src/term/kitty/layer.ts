// Draws the images that Unicode placeholders show, on a canvas over the
// terminal's screen, after each of its renders. A placeholder whose image is
// not there (it was sent before this terminal attached, or images are off) is
// blank, as a cell of no text.
import type { IBufferCell, IBufferLine, IDisposable, Terminal } from "@xterm/xterm";
import type { KittyImages } from "./images";
import { PLACEHOLDER_TEXT, placeholderRuns } from "./placeholders";

export interface Colors {
  background: string;
  /** The 16 ANSI colours. */
  ansi: readonly string[];
}

const CUBE = [0, 95, 135, 175, 215, 255];

/** A cell's background colour. */
function background(cell: IBufferCell, colors: Colors): string {
  const c = cell.getBgColor();
  if (cell.isBgRGB()) return `rgb(${(c >> 16) & 255},${(c >> 8) & 255},${c & 255})`;
  if (!cell.isBgPalette()) return colors.background;
  if (c < 16) return colors.ansi[c] ?? colors.background;
  if (c < 232) return `rgb(${CUBE[Math.floor((c - 16) / 36)]},${CUBE[Math.floor((c - 16) / 6) % 6]},${CUBE[(c - 16) % 6]})`;
  const g = 8 + (c - 232) * 10;
  return `rgb(${g},${g},${g})`;
}

export class ImageLayer {
  private canvas?: HTMLCanvasElement;
  private frame?: { win: Window; id: number };
  private drawn = false;
  private subs: IDisposable[];

  constructor(
    private readonly term: Terminal,
    private readonly images: KittyImages,
    private readonly colors: () => Colors,
    private readonly enabled: () => boolean,
    /** Whether the terminal has shown placeholders, which it looks for then. */
    private readonly active: () => boolean,
  ) {
    this.subs = [term.onRender(() => this.schedule()), term.onResize(() => this.schedule())];
  }

  /** Draws on the next frame of the window the terminal is in. */
  schedule(): void {
    const win = this.term.element?.ownerDocument.defaultView;
    if (!win || this.frame?.win === win) return;
    // A frame asked of a window the terminal left may never come.
    if (this.frame) this.frame.win.cancelAnimationFrame(this.frame.id);
    this.frame = {
      win,
      id: win.requestAnimationFrame(() => {
        this.frame = undefined;
        this.draw();
      }),
    };
  }

  draw(): void {
    const screen = this.term.element?.querySelector<HTMLElement>(".xterm-screen");
    if (!screen || !this.active()) {
      if (this.drawn) this.clear();
      return;
    }
    const doc = screen.ownerDocument;
    const dpr = doc.defaultView?.devicePixelRatio ?? 1;
    const w = screen.clientWidth;
    const h = screen.clientHeight;
    let canvas = this.canvas;
    if (!canvas || canvas.ownerDocument !== doc) {
      canvas?.remove();
      canvas = this.canvas = doc.createElement("canvas");
      canvas.className = "kitty-images";
    }
    if (canvas.parentElement !== screen) screen.appendChild(canvas);
    const pw = Math.round(w * dpr);
    const ph = Math.round(h * dpr);
    if (canvas.width !== pw || canvas.height !== ph) {
      canvas.width = pw;
      canvas.height = ph;
      canvas.style.width = `${w}px`;
      canvas.style.height = `${h}px`;
    }
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    ctx.imageSmoothingQuality = "high";
    this.drawn = true;

    const { cols, rows } = this.term;
    const cw = w / cols;
    const ch = h / rows;
    // Edges on device pixels, so that the rows of an image meet.
    const snap = (v: number) => Math.round(v * dpr) / dpr;
    const colors = this.colors();
    const enabled = this.enabled();
    const buf = this.term.buffer.active;
    const cell = buf.getNullCell();
    const read = (line: IBufferLine) => (x: number) => {
      line.getCell(x, cell);
      return { chars: cell.getChars(), fg: cell.isFgRGB() || cell.isFgPalette() ? cell.getFgColor() : undefined };
    };
    for (let y = 0; y < rows; y++) {
      const line = buf.getLine(buf.viewportY + y);
      if (!line || !line.translateToString(false).includes(PLACEHOLDER_TEXT)) continue;
      for (const run of placeholderRuns(read(line), cols)) {
        const x0 = snap(run.x * cw);
        const x1 = snap((run.x + run.width) * cw);
        const y0 = snap(y * ch);
        const y1 = snap((y + 1) * ch);
        line.getCell(run.x, cell);
        ctx.fillStyle = background(cell, colors);
        ctx.fillRect(x0, y0, x1 - x0, y1 - y0);
        const img = enabled ? this.images.get(run.id) : undefined;
        const pic = img?.picture;
        if (!img || !pic) continue;
        const place = this.images.placement(img);
        // The box the image is fit into, its aspect kept, and centred in.
        const boxW = (place?.cols || Math.ceil(pic.width / cw)) * cw;
        const boxH = (place?.rows || Math.ceil(pic.height / ch)) * ch;
        const scale = Math.min(boxW / pic.width, boxH / pic.height);
        const left = (run.x - run.col) * cw + (boxW - pic.width * scale) / 2;
        const top = (y - run.row) * ch + (boxH - pic.height * scale) / 2;
        const ix0 = Math.max(x0, snap(left));
        const ix1 = Math.min(x1, snap(left + pic.width * scale));
        const iy0 = Math.max(y0, snap(top));
        const iy1 = Math.min(y1, snap(top + pic.height * scale));
        if (ix1 <= ix0 || iy1 <= iy0) continue;
        const sx = Math.max(0, (ix0 - left) / scale);
        const sy = Math.max(0, (iy0 - top) / scale);
        const sw = Math.min(pic.width - sx, (ix1 - ix0) / scale);
        const sh = Math.min(pic.height - sy, (iy1 - iy0) / scale);
        if (sw > 0 && sh > 0) ctx.drawImage(pic.source, sx, sy, sw, sh, ix0, iy0, ix1 - ix0, iy1 - iy0);
      }
    }
  }

  dispose(): void {
    if (this.frame) this.frame.win.cancelAnimationFrame(this.frame.id);
    this.frame = undefined;
    this.subs.forEach((s) => s.dispose());
    this.canvas?.remove();
    this.canvas = undefined;
  }

  private clear(): void {
    this.drawn = false;
    const c = this.canvas;
    c?.getContext("2d")?.clearRect(0, 0, c.width, c.height);
  }
}
