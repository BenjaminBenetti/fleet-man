import { describe, expect, it } from "vitest";
import { chooseDesktop, desktopLabel, desktopNameProblem, nextDesktopName } from "./desktops";

const xfce = { id: "xfce", name: "Xfce", installed: false, canRequestAccelerator: false, unavailableReason: "" };
const plasma = { id: "kde", name: "KDE Plasma", installed: true, canRequestAccelerator: false, unavailableReason: "" };
const gnome = { id: "gnome", name: "GNOME", installed: true, canRequestAccelerator: false, unavailableReason: "No compatible compositor" };
const sessions = [
  { id: "a", name: "kde-1", environment: "kde", environmentName: "KDE Plasma" },
  { id: "b", name: "kde-3", environment: "kde", environmentName: "KDE Plasma" },
];

describe("Desktop environment picker", () => {
  it("prefers an installed and available desktop unless the user picked one", () => {
    const options = [xfce, gnome, plasma];
    expect(chooseDesktop(options, "")).toBe(plasma);
    expect(chooseDesktop(options, "xfce")).toBe(xfce);
    expect(chooseDesktop(options, "gnome")).toBe(gnome);
    expect(chooseDesktop([gnome, xfce], "kde")).toBe(xfce);
    expect(chooseDesktop([gnome], "")?.unavailableReason).toBe(gnome.unavailableReason);
    expect(chooseDesktop([], "")).toBeUndefined();
  });

  it("uses the daemon's display names and can show unfamiliar environments", () => {
    expect(desktopLabel(sessions[0]!)).toBe("KDE Plasma");
    expect(desktopLabel({ ...sessions[0]!, environment: "other", environmentName: "" })).toBe("other");
  });
});

describe("Desktop names", () => {
  it("previews the first free name and accepts auto naming", () => {
    expect(nextDesktopName(sessions, "kde")).toBe("kde-2");
    expect(nextDesktopName(sessions, "xfce")).toBe("xfce-1");
    expect(desktopNameProblem("   ", sessions)).toBe("");
  });

  it("checks trimmed names but excludes the desktop being renamed", () => {
    expect(desktopNameProblem(" kde-1 ", sessions)).toMatch(/already exists/);
    expect(desktopNameProblem("kde-1", sessions, "a")).toBe("");
    expect(desktopNameProblem("kde-3", sessions, "a")).toMatch(/already exists/);
    expect(desktopNameProblem("KDE-1", sessions)).toBe("");
    expect(desktopNameProblem("not~tmux:1.0", sessions)).toBe("");
  });

  it("uses the same Unicode limit as the daemon and rejects control characters", () => {
    expect(desktopNameProblem("🚀".repeat(64), [])).toBe("");
    expect(desktopNameProblem("🚀".repeat(65), [])).toMatch(/64/);
    expect(desktopNameProblem("a\u0080b", [])).toMatch(/control/);
    expect(desktopNameProblem("a\nb", [])).toMatch(/control/);
  });
});
