import { describe, expect, it } from "vitest";
import { keepsCtrlV, pastes, remotePath } from "./attach";

describe("remotePath", () => {
  it("gives a file a name of its own that needs no quotes", () => {
    expect(remotePath("/home/me/Screenshot 2026-11-30 at 10.22.33\u202fPM.png", "a1b2c3")).toBe("/tmp/Screenshot_2026-11-30_at_10.22.33_PM-a1b2c3.png");
    expect(remotePath("C:\\Users\\me\\shot.png", "a1b2c3")).toBe("/tmp/shot-a1b2c3.png");
    expect(remotePath("/x/folder", "a1b2c3")).toBe("/tmp/folder-a1b2c3");
    expect(remotePath("/x/-rf.png", "a1b2c3")).toBe("/tmp/rf-a1b2c3.png");
    expect(remotePath("/x/図.png", "a1b2c3")).toBe("/tmp/_-a1b2c3.png");
  });
});

describe("pastes", () => {
  it("pastes each image by itself, and other files together", () => {
    expect(pastes(["/tmp/a.png", "/tmp/b.JPG"])).toEqual(["/tmp/a.png ", "/tmp/b.JPG "]);
    expect(pastes(["/tmp/a.txt", "/tmp/b c.txt", "/tmp/d.png", "/tmp/e.txt"])).toEqual(["/tmp/a.txt '/tmp/b c.txt' ", "/tmp/d.png ", "/tmp/e.txt "]);
    expect(pastes([])).toEqual([]);
  });
});

describe("keepsCtrlV", () => {
  it("leaves the key to shells and editors", () => {
    for (const c of [["bash"], ["-zsh"], ["nvim"], ["/usr/bin/vim"], ["vim.tiny"], ["git", "less"], ["sh", "bash"], []]) expect(keepsCtrlV(c)).toBe(true);
  });
  it("attaches in anything else", () => {
    for (const c of [["claude"], ["codex"], ["node"], ["2.1.332"], ["bash", "claude", "bash"], ["bashful"]]) expect(keepsCtrlV(c)).toBe(false);
  });
});
