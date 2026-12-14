import { describe, expect, it, vi } from "vitest";
import { copiedFiles, copiedImages, fileFormats, fileSelection } from "./clipboard";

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
  it("keeps original files when a file manager also offers pixels", async () => {
    const picture = vi.fn().mockResolvedValue("/private/image.png");
    expect(await fileSelection(["file:///tmp/original.gif\r\nfile:///tmp/readme"], picture)).toEqual({
      paths: ["/tmp/original.gif", "/tmp/readme"],
    });
    expect(picture).not.toHaveBeenCalled();
  });
  it("accepts screenshots and the image data copied with a web URL", async () => {
    const picture = async () => "/private/image.png";
    for (const lists of [[], ["https://example.org/image.jpg"]]) {
      expect(await fileSelection(lists, picture)).toEqual({ paths: ["/private/image.png"], temporary: true });
    }
    expect(await fileSelection([], async () => undefined)).toEqual({ paths: [] });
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
