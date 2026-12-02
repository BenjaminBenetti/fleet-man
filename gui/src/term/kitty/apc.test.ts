import { describe, expect, it } from "vitest";
import { ApcFilter } from "./apc";

const enc = new TextEncoder();
const dec = new TextDecoder();

function run(chunks: string[]): { out: string; commands: string[] } {
  const commands: string[] = [];
  const f = new ApcFilter((b) => commands.push(b));
  const out = chunks.map((c) => dec.decode(f.feed(enc.encode(c)))).join("");
  return { out, commands };
}

const CMD = "\x1b_Ga=T,f=100,i=7;QUJD\x1b\\";

describe("ApcFilter", () => {
  it("passes output without commands through as is", () => {
    const f = new ApcFilter(() => undefined);
    const b = enc.encode("hello \x1b[31mred\x1b[0m \x1b]0;title\x07");
    expect(f.feed(b)).toBe(b);
  });

  it("takes a command out of the output", () => {
    expect(run([`before${CMD}after`])).toEqual({ out: "beforeafter", commands: ["Ga=T,f=100,i=7;QUJD"] });
  });

  it("takes commands split at any byte", () => {
    const text = `a\x1b[1mb${CMD}c${CMD}\x1b`;
    for (let at = 0; at <= text.length; at++) {
      for (let at2 = at; at2 <= text.length; at2 += 3) {
        const got = run([text.slice(0, at), text.slice(at, at2), text.slice(at2), "[0m"]);
        expect(got, `split at ${at}, ${at2}`).toEqual({ out: "a\x1b[1mbc\x1b[0m", commands: ["Ga=T,f=100,i=7;QUJD", "Ga=T,f=100,i=7;QUJD"] });
      }
    }
  });

  it("leaves other APC strings to the terminal", () => {
    expect(run(["x\x1b_other\x1b\\y"])).toEqual({ out: "x\x1b_other\x1b\\y", commands: [] });
  });

  it("drops a command that an escape cuts short, and keeps what follows", () => {
    expect(run(["\x1b_Gi=1;AB\x1b[31mred"])).toEqual({ out: "\x1b[31mred", commands: [] });
  });

  it("drops a command too long to be one", () => {
    const f = new ApcFilter(() => expect.unreachable());
    f.feed(enc.encode("\x1b_Gi=1;"));
    const big = new Uint8Array(1 << 20).fill(0x41);
    for (let i = 0; i < 5; i++) expect(f.feed(big).length).toBe(0);
    expect(dec.decode(f.feed(enc.encode("\x1b\\after")))).toBe("after");
  });

  it("keeps bytes of other characters whole", () => {
    expect(run(["héllo ", "\u{10EEEE}̅", CMD, "✓"]).out).toBe("héllo \u{10EEEE}̅✓");
  });
});
