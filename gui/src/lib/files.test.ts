import { describe, expect, it } from "vitest";
import { basename, breadcrumbs, compactFiles, formatOf, inside, listed, nameParts, parentOf, selectFiles, type FileEntry } from "./files";
import { readLimit } from "./filePreviews";

const entry = (name: string, size = 1, time = 1, kind: FileEntry["kind"] = "file"): FileEntry => ({ name, size, time, kind });
const entries = [entry("a10", 3, 2), entry("a2", 2, 3), entry(".hidden"), entry("z", 5, 0, "folder")];

describe("file browser", () => {
  it("uses compact navigation at sidebar widths, ignoring hidden panels", () => {
    expect([0, 160, 296, 445, 446, 800].map(compactFiles)).toEqual([false, true, true, true, false, false]);
  });
  it("keeps the extension readable separately from a truncated name in the sidebar", () => {
    expect(nameParts(entry("summer.notes.JPG"))).toEqual(["summer.notes", ".JPG"]);
    expect(nameParts(entry(".gitignore"))).toEqual([".gitignore", ""]);
    expect(nameParts(entry("v1.2", 0, 0, "folder"))).toEqual(["v1.2", ""]);
    expect(nameParts(entry("notes.a very long label"))).toEqual(["notes.a very long label", ""]);
  });
  it("navigates all the way to the instance root without a double slash", () => {
    expect(inside("/", "Work Space")).toBe("/Work Space");
    expect(parentOf("/Work Space")).toBe("/");
    expect(parentOf("/")).toBe("/");
    expect(basename("/Work Space/read me.txt")).toBe("read me.txt");
    expect(breadcrumbs("/Work Space/d")).toEqual([
      { name: "/", path: "/" }, { name: "Work Space", path: "/Work Space" }, { name: "d", path: "/Work Space/d" },
    ]);
  });
  it("keeps folders first, filters names, and sorts numbers naturally", () => {
    expect(listed(entries, "", false, "name", false).map((e) => e.name)).toEqual(["z", "a2", "a10"]);
    expect(listed(entries, "", false, "time", true).map((e) => e.name)).toEqual(["z", "a2", "a10"]);
    expect(listed(entries, "A", false, "size", true).map((e) => e.name)).toEqual(["a10", "a2"]);
    expect(listed(entries, "hidden", true, "name", false)).toEqual([entries[2]]);
    expect(entries[0]!.name).toBe("a10");
  });
  it("ranges in display order, with modifiers to toggle and extend", () => {
    const rows = listed(entries, "", false, "name", false);
    expect(selectFiles(rows, ["a10"], "a2", "a10", true, false)).toEqual(["a2", "a10"]);
    expect(selectFiles(rows, ["z"], "a2", "a10", true, true)).toEqual(["z", "a2", "a10"]);
    expect(selectFiles(rows, ["z", "a2"], "z", "z", false, true)).toEqual(["a2"]);
    expect(selectFiles(rows, ["z"], "a10", ".hidden", true, false)).toEqual(["a10"]);
  });
  it("recognizes media, fonts, documents and source without mistaking a README image for text", () => {
    for (const name of ["README", "Dockerfile.dev", ".gitignore", "setup.tsx", "main.go", "notes.MD"]) expect(formatOf(name)).toBe("text");
    expect(formatOf("README.png")).toBe("image");
    expect(formatOf("movie.MOV")).toBe("video");
    expect(formatOf("recording.flac")).toBe("audio");
    expect(formatOf("font.woff2")).toBe("font");
    expect(formatOf("book.epub")).toBe("document");
    expect(formatOf("invoice.PDF")).toBe("pdf");
    expect(formatOf("data.zip")).toBe("archive");
    expect(formatOf("unknown.exe")).toBeUndefined();
  });
  it("bounds remote reads and skips unknown files, special files and folders", () => {
    const huge = 100 * 1024 * 1024;
    expect(readLimit(entry("large.txt", huge), false)).toBe(4096);
    expect(readLimit(entry("large.txt", huge), true)).toBe(256 * 1024);
    expect(readLimit(entry("large.mov", huge), false)).toBe(4 * 1024 * 1024);
    expect(readLimit(entry("large.mov", huge), true)).toBe(0);
    expect(readLimit(entry("large.zip", huge), false)).toBe(0);
    expect(readLimit(entry("empty.pdf", 0), true)).toBe(0);
    expect(readLimit(entry("image.jpg", 1234), false)).toBe(1234);
    expect(readLimit(entry("hello.bin"), false)).toBe(0);
    expect(readLimit(entry("fake.png", 1, 1, "other"), false)).toBe(0);
    expect(readLimit(entry("fake.png", 1, 1, "folder"), true)).toBe(0);
  });
});
