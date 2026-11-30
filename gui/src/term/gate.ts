/** A wait that what is typed stays behind. */
export interface Hold {
  cancelled: boolean;
  /** What it waits for, as shown; nothing for a short one, which no key ends. */
  text: string;
  say(text: string): void;
  /** Goes before what was typed since. */
  send(data: string): void;
  release(): void;
}

const ESC = "\x1b";
const CTRL_C = "\x03";

/** Keeps a terminal's input in order: while something is on its way, what is
 * typed waits. Escape stops the wait, and so does Ctrl+C. */
export class Gate {
  private holds: Hold[] = [];
  private waiting: string[] = [];

  constructor(
    private write: (data: string) => void,
    private show: (text: string) => void,
  ) {}

  send(data: string): void {
    if (!this.holds.length) return this.write(data);
    const shown = this.holds.some((h) => h.text);
    if (!shown || (data !== ESC && data !== CTRL_C)) return void this.waiting.push(data);
    for (const h of this.holds) h.cancelled = true;
    if (data === CTRL_C) this.waiting.push(data);
    this.holds = [];
    this.flush();
  }

  hold(text: string): Hold {
    const h: Hold = {
      cancelled: false,
      text,
      say: (s) => {
        h.text = s;
        this.refresh();
      },
      send: (data) => void (h.cancelled || this.write(data)),
      release: () => {
        this.holds = this.holds.filter((x) => x !== h);
        this.flush();
      },
    };
    this.holds.push(h);
    this.refresh();
    return h;
  }

  private flush(): void {
    if (!this.holds.length) for (const d of this.waiting.splice(0)) this.write(d);
    this.refresh();
  }

  private refresh(): void {
    this.show(this.holds.findLast((h) => h.text)?.text ?? "");
  }
}
