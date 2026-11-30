import { describe, expect, it } from "vitest";
import { copiedImages } from "./clipboard";

describe("copiedImages", () => {
  it("reads what file managers copy", () => {
    expect(copiedImages(["file:///home/me/a%20b.png\r\nfile:///tmp/c.JPG\r\n"])).toEqual(["/home/me/a b.png", "/tmp/c.JPG"]);
    expect(copiedImages(["", "copy\nfile:///tmp/a.png"])).toEqual(["/tmp/a.png"]);
  });
  it("takes nothing else", () => {
    expect(copiedImages(["file:///tmp/a.png\nfile:///tmp/b.txt"])).toEqual([]);
    expect(copiedImages(["", "see file:///tmp/a.png", "/tmp/a.png", "https://x/a.png"])).toEqual([]);
    expect(copiedImages([])).toEqual([]);
  });
});
