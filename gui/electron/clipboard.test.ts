import { describe, expect, it, vi } from "vitest";
import { copiedFiles, copiedImages, FileClipboard, fileFormats, fileSelection } from "./clipboard";

describe("desktop file clipboard", () => {
  it("uses a single Wayland offer for the entire download", async () => {
    const read = vi.fn();
    const write = vi.fn();
    const clipboard = new FileClipboard(true, read, write);
    await clipboard.reserve("/tmp/stage");
    expect(await clipboard.current()).toBe("/tmp/stage");
    expect(write).not.toHaveBeenCalled();
    const paths = ["/tmp/stage/a b.txt", "/tmp/stage/folder"];
    expect(await clipboard.publish(paths, true)).toBe(true);
    expect(write).toHaveBeenCalledExactlyOnceWith(fileFormats(paths, process.platform === "linux"));
    expect(read).not.toHaveBeenCalled();
    expect(await clipboard.current()).toBeUndefined();
  });
  it("holds a completed Wayland selection while Fleet is in the background", async () => {
    const write = vi.fn();
    const clipboard = new FileClipboard(true, vi.fn(), write);
    await clipboard.reserve("/tmp/stage");
    expect(await clipboard.publish(["/tmp/stage/file"], false)).toBe("focus");
    expect(write).not.toHaveBeenCalled();
    expect(await clipboard.publish(["/tmp/stage/file"], true)).toBe(true);
    expect(write).toHaveBeenCalledOnce();
  });
  it("never publishes a cancelled or superseded download", async () => {
    const write = vi.fn();
    const clipboard = new FileClipboard(true, vi.fn(), write);
    await clipboard.reserve("/tmp/first");
    await clipboard.reserve("/tmp/second");
    clipboard.cancel("/tmp/first");
    expect(await clipboard.publish(["/tmp/first/file"], true)).toBe(false);
    expect(await clipboard.current()).toBe("/tmp/second");
    clipboard.cancel("/tmp/second");
    expect(await clipboard.publish(["/tmp/second/file"], true)).toBe(false);
    expect(write).not.toHaveBeenCalled();
  });
  it("keeps a newer native clipboard when the desktop uses markers", async () => {
    const write = vi.fn();
    const read = vi.fn().mockResolvedValueOnce(Buffer.from("/tmp/stage")).mockResolvedValue(undefined);
    const clipboard = new FileClipboard(false, read, write);
    await clipboard.reserve("/tmp/stage");
    expect(await clipboard.current()).toBe("/tmp/stage");
    expect(await clipboard.publish(["/tmp/stage/file"], false)).toBe(false);
    expect(write).toHaveBeenCalledExactlyOnceWith({ 'electron application/osclipboard;format="org.fleet.pending-files"': "/tmp/stage" });
    expect(await clipboard.current()).toBeUndefined();
  });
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
