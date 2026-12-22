// A terminal bound to a PTY the bridge runs.
import { ClipboardAddon } from "@xterm/addon-clipboard";
import { FitAddon } from "@xterm/addon-fit";
import { SearchAddon } from "@xterm/addon-search";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import { Terminal, type ITheme } from "@xterm/xterm";
import { bridge, BridgeError, errorText, type Stream } from "../api/client";
import { host, mac } from "../api/host";
import { ui, useUI, type Prefs } from "../store/ui";
import { currentTheme } from "../theme/current";
import { attachFiles, pathsOf } from "./attach";
import { Gate, type Hold } from "./gate";
import { ApcFilter } from "./kitty/apc";
import { decodePicture } from "./kitty/decode";
import { KittyImages } from "./kitty/images";
import { ImageLayer, type Colors } from "./kitty/layer";
import { hasPlaceholder } from "./kitty/placeholders";

export interface Source {
  method: "pty.attach" | "pty.local";
  params: Record<string, unknown>;
}

export interface Exit {
  code: number;
  error?: string;
}

export type TermState = { state: "connecting" } | { state: "running" } | { state: "exited"; exit: Exit } | { state: "lost"; reason: string };

/** Keys the GUI takes from a terminal; true when it handled one. */
export type KeyHook = (e: KeyboardEvent, t: FleetTerminal) => boolean;

let keyHook: KeyHook = () => false;
export function setTerminalKeys(fn: KeyHook): void {
  keyHook = fn;
}

const MONO = '"JetBrains Mono Variable", "JetBrains Mono", ui-monospace, "SF Mono", Menlo, Consolas, "DejaVu Sans Mono", monospace';

export function termTheme(): ITheme {
  const t = currentTheme().terminal;
  const [black, red, green, yellow, blue, magenta, cyan, white, brightBlack, brightRed, brightGreen, brightYellow, brightBlue, brightMagenta, brightCyan, brightWhite] = t.ansi;
  return {
    background: t.background, foreground: t.foreground, cursor: t.cursor, cursorAccent: t.cursorAccent, selectionBackground: t.selectionBackground,
    black, red, green, yellow, blue, magenta, cyan, white, brightBlack, brightRed, brightGreen, brightYellow, brightBlue, brightMagenta, brightCyan, brightWhite,
  };
}

/** The answer to XTVERSION, the name tmux asks of its client's terminal and
 * tells programs as #{client_termtype}. Those that draw with Kitty graphics in
 * tmux, such as Codex, look for kitty there, which is what the images are. */
const XTVERSION = "\x1bP>|kitty(fleet) xterm.js\x1b\\";

function imageColors(): Colors {
  const t = currentTheme().terminal;
  return { background: t.background, ansi: t.ansi };
}

export class FleetTerminal {
  readonly term: Terminal;
  readonly element: HTMLDivElement;
  readonly search = new SearchAddon();
  private fit = new FitAddon();
  private webgl?: WebglAddon;
  private stream?: Stream;
  private observer?: ResizeObserver;
  private opened = false;
  /** The document xterm.js was last told of. */
  private home?: Document;
  private disposed = false;
  private unsubscribe: () => void;
  private gate = new Gate((d) => this.write(d), (text) => this.showNote(text));
  /** What is being pasted for. */
  private ahead?: Hold;
  private note?: HTMLDivElement;
  /** The images programs draw with Kitty graphics, which xterm.js does not. */
  private images = new KittyImages(decodePicture, () => this.layer.schedule());
  private kitty = new ApcFilter((body) => ui().prefs.termImages && this.images.command(body));
  private layer: ImageLayer;
  /** Placeholders have been in the output: the layer looks for them. */
  private placeholders = false;
  state: TermState = { state: "connecting" };
  onState?: (s: TermState) => void;
  onFocus?: () => void;
  onTitle?: (t: string) => void;
  onActivity?: () => void;
  /** The conversation a coding agent of this machine is in, whenever it is another one. */
  onSession?: (id: string) => void;

  constructor(public source: Source) {
    const p = ui().prefs;
    this.element = document.createElement("div");
    this.element.className = "term";
    this.term = new Terminal({
      allowProposedApi: true,
      scrollback: p.termScrollback,
      macOptionIsMeta: true,
      rightClickSelectsWord: false,
      // Held while tmux has the mouse, a selection is the terminal's own.
      macOptionClickForcesSelection: true,
      theme: termTheme(),
      ...options(p),
    });
    this.term.loadAddon(this.fit);
    this.term.loadAddon(this.search);
    this.term.loadAddon(new Unicode11Addon());
    this.term.unicode.activeVersion = "11";
    this.term.loadAddon(
      new WebLinksAddon((e, uri) => {
        if (mac ? e.metaKey : e.ctrlKey) void host.openExternal(uri);
      }),
    );
    // Programs may write the clipboard; none may read it.
    this.term.loadAddon(
      new ClipboardAddon(undefined, {
        readText: () => "",
        writeText: async (_sel, text) => {
          if (!text) return;
          await host.writeClipboard(text);
          if (host.init.platform === "linux") await host.writeClipboard(text, true);
        },
      }),
    );
    this.layer = new ImageLayer(this.term, this.images, imageColors, () => ui().prefs.termImages, () => this.placeholders);
    // Only a session's terminal has tmux for a client, which asks.
    const tmux = source.method === "pty.attach" && !!source.params["session"];
    this.term.parser.registerCsiHandler({ prefix: ">", final: "q" }, (params) => {
      if (!tmux || !ui().prefs.termImages || params.some((p) => p !== 0)) return false;
      this.write(XTVERSION);
      return true;
    });
    this.term.attachCustomKeyEventHandler((e) => {
      if (e.type === "keydown" && keyHook(e, this)) {
        e.preventDefault();
        e.stopPropagation();
        return false;
      }
      return true;
    });
    this.term.onData((d) => (this.ahead ? this.ahead.send(d) : this.send(d)));
    this.term.onBinary((d) => this.stream?.write(Uint8Array.from(d, (c) => c.charCodeAt(0) & 0xff)));
    this.term.onResize(({ cols, rows }) => this.stream?.feed({ resize: { cols, rows } }));
    this.term.onTitleChange((t) => this.onTitle?.(t));
    this.term.onSelectionChange(() => {
      const text = this.term.getSelection();
      if (!text) return;
      if (host.init.platform === "linux") void host.writeClipboard(text, true);
      if (ui().prefs.copyOnSelect) void host.writeClipboard(text);
    });
    this.unsubscribe = useUI.subscribe((s, prev) => {
      if (s.prefs !== prev.prefs) this.restyle();
    });
  }

  /** Puts the terminal into a container, which may be in another window. */
  mount(container: HTMLElement): void {
    container.appendChild(this.element);
    if (!this.opened) {
      this.opened = true;
      this.term.open(this.element);
      this.home = this.element.ownerDocument;
      // Before xterm.js takes the press, which may start a drag it reports.
      this.element.addEventListener("mousedown", () => this.adopt(), true);
      this.element.addEventListener("focusin", () => this.onFocus?.());
      this.element.addEventListener("auxclick", (e) => {
        if (e.button !== 1 || host.init.platform !== "linux") return;
        e.preventDefault();
        void host.readClipboard(true).then((t) => this.paste(t));
      });
      this.element.addEventListener("paste", (e) => {
        const files = [...(e.clipboardData?.files ?? [])].filter((f) => f.type.startsWith("image/"));
        if (!files.length || e.clipboardData?.getData("text/plain")) return;
        e.preventDefault();
        e.stopPropagation();
        void attachFiles(this, pathsOf(files, this.element.ownerDocument));
      }, true);
      // The middle button pastes; it is not a click for the program.
      this.element.addEventListener("mousedown", (e) => e.button === 1 && host.init.platform === "linux" && e.stopPropagation(), true);
    }
    this.adopt();
    this.useWebgl();
    this.observer?.disconnect();
    const Observer = container.ownerDocument.defaultView?.ResizeObserver ?? ResizeObserver;
    let frame = 0;
    this.observer = new Observer(() => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => this.refit());
    });
    this.observer.observe(this.element);
    this.refit();
    if (!this.stream) this.connect();
  }

  /** Tells xterm.js of the document the terminal is now in. xterm.js 6.0
   * listens for the rest of a drag it reports to the program (tmux's selection,
   * which copies) in the document it was opened in: in another window the
   * program would get the press alone, and the next drag in the first window
   * would go to this terminal. Later versions listen in the element's own
   * document; this one is told by its field. It is not opened again, which
   * would move it to the new window as well: xterm.js asks its window for the
   * frames it paints in, and one asked of a window that then closes never
   * comes, after which the terminal paints no more. The main window, which it
   * keeps, outlives the others. */
  private adopt(): void {
    const doc = this.element.ownerDocument;
    if (!this.opened || this.home === doc) return;
    this.home = doc;
    const core = (this.term as unknown as { _core?: { _document?: Document } })._core;
    if (core && "_document" in core) core._document = doc;
  }

  refit(): void {
    if (this.disposed || !this.element.isConnected || this.element.clientWidth < 20 || this.element.clientHeight < 20) return;
    const d = this.fit.proposeDimensions();
    if (!d || !Number.isFinite(d.cols) || !Number.isFinite(d.rows)) return;
    const cols = Math.max(2, d.cols);
    const rows = Math.max(2, d.rows);
    if (cols !== this.term.cols || rows !== this.term.rows) this.term.resize(cols, rows);
  }

  connect(): void {
    if (this.disposed) return;
    this.set({ state: "connecting" });
    let ended = false;
    const stream = bridge().stream<{ exit?: Exit; ready?: boolean; session?: string }>(
      this.source.method,
      { ...this.source.params, size: { cols: this.term.cols, rows: this.term.rows }, images: ui().prefs.termImages },
      {
        data: (b) => {
          if (this.state.state === "connecting") this.set({ state: "running" });
          if (!this.placeholders && hasPlaceholder(b)) this.placeholders = true;
          this.term.write(this.kitty.feed(b));
          this.onActivity?.();
        },
        event: (e) => {
          if (e.session && this.stream === stream) this.onSession?.(e.session);
          if (!e.exit) return;
          ended = true;
          this.set({ state: "exited", exit: e.exit });
        },
      },
    );
    this.stream = stream;
    stream.done.then(
      () => {
        if (this.stream !== stream || this.disposed) return;
        if (!ended) this.set({ state: "lost", reason: "The connection ended" });
      },
      (e: unknown) => {
        if (this.stream !== stream || this.disposed) return;
        const lost = e instanceof BridgeError && (e.code === "Unavailable" || e.code === "Canceled");
        this.set(lost ? { state: "lost", reason: errorText(e) } : { state: "exited", exit: { code: -1, error: errorText(e) } });
      },
    );
  }

  /** Attaches again after the PTY ended; with params, to what they name. */
  reconnect(params?: Source["params"]): void {
    if (params) this.source = { ...this.source, params };
    this.stream?.cancel();
    this.stream = undefined;
    this.kitty.reset();
    this.images.clear();
    this.term.reset();
    this.connect();
  }

  send(d: string): void {
    this.gate.send(d);
  }

  /** Keeps what is typed until something that goes before it is there. */
  hold(text: string): Hold {
    return this.gate.hold(text);
  }

  /** Pastes ahead of what is kept back. */
  pasteIn(h: Hold, text: string): void {
    if (this.disposed) return;
    this.ahead = h;
    this.term.paste(text);
    this.ahead = undefined;
  }

  private showNote(text: string): void {
    this.note?.remove();
    this.note = undefined;
    if (!text) return;
    this.note = this.element.ownerDocument.createElement("div");
    this.note.className = "term-wait";
    this.note.textContent = `${text} Esc cancels`;
    this.element.appendChild(this.note);
  }

  private write(d: string): void {
    if (this.state.state === "running" || this.state.state === "connecting") this.stream?.write(new TextEncoder().encode(d));
  }

  paste(text: string): void {
    if (text) this.term.paste(text);
  }

  async copy(): Promise<boolean> {
    const text = this.term.getSelection();
    if (!text) return false;
    await host.writeClipboard(text);
    return true;
  }

  async pasteClipboard(): Promise<void> {
    const images = await host.clipboardImages();
    if (images.length) return attachFiles(this, images);
    this.paste(await host.readClipboard());
  }

  focus(): void {
    this.term.focus();
  }

  dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    this.unsubscribe();
    this.observer?.disconnect();
    this.stream?.cancel();
    this.webgl?.dispose();
    this.layer.dispose();
    this.images.clear();
    this.term.dispose();
    this.element.remove();
  }

  private set(s: TermState): void {
    this.state = s;
    this.onState?.(s);
  }

  private restyle(): void {
    const p = ui().prefs;
    Object.assign(this.term.options, options(p), { theme: termTheme(), scrollback: p.termScrollback });
    if (this.opened && p.termWebgl !== !!this.webgl) this.useWebgl();
    this.refit();
    this.layer.schedule();
  }

  /** The GPU renderer belongs to one document, so it is made anew in each. */
  private useWebgl(): void {
    this.webgl?.dispose();
    this.webgl = undefined;
    if (!ui().prefs.termWebgl) return;
    try {
      const gl = new WebglAddon();
      gl.onContextLoss(() => {
        gl.dispose();
        if (this.webgl === gl) this.webgl = undefined;
      });
      this.term.loadAddon(gl);
      this.webgl = gl;
    } catch {
      // The DOM renderer does.
    }
  }
}

function options(p: Prefs) {
  return {
    fontFamily: p.termFont ? `"${p.termFont}", ${MONO}` : MONO,
    fontSize: p.termFontSize,
    lineHeight: p.termLineHeight,
    cursorStyle: p.termCursor,
    cursorBlink: true,
  } as const;
}
