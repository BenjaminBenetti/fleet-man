// Takes Kitty graphics commands (APC G … ST) out of a terminal's output.
// xterm.js drops APC strings unread, so they are read here, before it.

const ESC = 0x1b;
const APC = 0x5f; // _
const G = 0x47;
const BACKSLASH = 0x5c;

/** A command longer than this is dropped: kitty's own chunks are 4096 bytes. */
const LIMIT = 4 << 20;

const latin1 = new TextDecoder("latin1");
const EMPTY = new Uint8Array(0);

export class ApcFilter {
  /** In a command: its text so far, from G, or false when it is being dropped. */
  private body: string | false | undefined;
  private size = 0;
  /** The start of a sequence that the last output ended in. */
  private held = EMPTY;

  constructor(private readonly onCommand: (body: string) => void) {}

  /** The output without the commands, which go to onCommand. */
  feed(chunk: Uint8Array): Uint8Array {
    let b = chunk;
    if (this.held.length) {
      b = new Uint8Array(this.held.length + chunk.length);
      b.set(this.held);
      b.set(chunk, this.held.length);
      this.held = EMPTY;
    }
    const kept: Uint8Array[] = [];
    let text = 0;
    let i = 0;
    while (i < b.length) {
      if (this.body === undefined) {
        const e = b.indexOf(ESC, i);
        if (e < 0) break;
        if (e + 1 < b.length && b[e + 1] !== APC) {
          i = e + 1;
          continue;
        }
        if (e + 2 < b.length && b[e + 2] !== G) {
          // Another APC string: xterm.js's.
          i = e + 2;
          continue;
        }
        kept.push(b.subarray(text, e));
        if (e + 2 >= b.length) {
          this.held = b.slice(e);
          text = i = b.length;
          break;
        }
        this.body = "G";
        this.size = 1;
        text = i = e + 3;
        continue;
      }
      const e = b.indexOf(ESC, i);
      this.add(b.subarray(i, e < 0 ? b.length : e));
      if (e < 0 || e + 1 >= b.length) {
        if (e >= 0) this.held = b.slice(e);
        text = i = b.length;
        break;
      }
      const body = this.body;
      this.body = undefined;
      if (b[e + 1] === BACKSLASH) {
        if (body !== false) this.onCommand(body);
        text = i = e + 2;
      } else {
        // An escape that is not ST cuts the command short and starts what is next.
        text = i = e;
      }
    }
    if (this.body === undefined && text < b.length) kept.push(text ? b.subarray(text) : b);
    if (kept.length === 1) return kept[0]!;
    const out = new Uint8Array(kept.reduce((n, k) => n + k.length, 0));
    let at = 0;
    for (const k of kept) {
      out.set(k, at);
      at += k.length;
    }
    return out;
  }

  reset(): void {
    this.body = undefined;
    this.held = EMPTY;
  }

  private add(part: Uint8Array): void {
    if (this.body === false || !part.length) return;
    this.size += part.length;
    if (this.size > LIMIT) this.body = false;
    else this.body += latin1.decode(part);
  }
}
