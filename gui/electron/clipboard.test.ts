import { describe, expect, it } from "vitest";
import { copiedFiles, copiedImages, fileFormats } from "./clipboard";

describe("desktop file clipboard", () => {
  it("round-trips every selected file once, including reserved characters", () => {
    const files = ["/tmp/a b#100%.png", "/home/me/☃\n?.txt", "/tmp/folder"];
    const formats = fileFormats(files, true);
    expect(copiedFiles(Object.values(formats))).toEqual(files);
    expect(copiedFiles([Object.values(formats)[1]!])).toEqual(files);
    expect(Object.values(formats)[1]).toMatch(/^copy\nfile:\/\//);
    expect(Object.keys(fileFormats(files, false))).toEqual(["text/uri-list"]);
  });
  it("rejects ordinary paths, non-files and invalid URLs", () => {
    expect(copiedFiles(["/home/me/private", "https://example.org/a", "file:///tmp/%00", "file:///incomplete%"])).toEqual([]);
    expect(copiedFiles(["# ignored\nfile:///tmp/a\r\n\0file:///tmp/b\r\n"])).toEqual(["/tmp/a", "/tmp/b"]);
  });
});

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
