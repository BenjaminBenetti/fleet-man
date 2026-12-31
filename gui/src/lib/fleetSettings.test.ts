import { describe, expect, it } from "vitest";
import { acceleratorOptions, instanceMemoryLimitText, MAX_INSTANCE_MEMORY_GB, parseInstanceMemoryLimit } from "./fleetSettings";

describe("accelerator choices", () => {
  it("always offers Auto for remote clusters, even with no Docker devices", () => {
    expect(acceleratorOptions("auto", [])).toEqual([{ value: "auto", label: "Auto" }]);
  });
  it("offers the daemon's devices and preserves a disconnected selection", () => {
    const devices = [{ id: "renderD128", name: "Intel Arc" }, { id: "nvidia", name: "NVIDIA GPU" }];
    const listed = acceleratorOptions("nvidia", devices);
    expect(listed.map((d) => d.value)).toEqual(["auto", "renderD128", "nvidia"]);
    expect(listed[1]?.label).toBe("Intel Arc");
    expect(acceleratorOptions("renderD129", devices)).toEqual([...listed, { value: "renderD129", label: "renderD129 · Unavailable", disabled: true }]);
    expect(acceleratorOptions("renderD129", undefined).at(-1)?.label).toBe("renderD129");
  });
});

describe("instance memory limit", () => {
  // The GUI refuses what the server's ValidateInstanceMemoryLimitGB refuses, so
  // a typo is caught at the field instead of as a failed save.
  it("reads blank and 0 as no limit, and a number of GB as itself", () => {
    expect(parseInstanceMemoryLimit("")).toBe(0);
    expect(parseInstanceMemoryLimit(" 0 ")).toBe(0);
    expect(parseInstanceMemoryLimit("12")).toBe(12);
    expect(parseInstanceMemoryLimit("12.5 GB")).toBe(12.5);
    expect(parseInstanceMemoryLimit("0.5")).toBe(0.5);
  });

  it("refuses what docker or the server would refuse", () => {
    for (const bad of ["0.1", "-4", "lots", String(MAX_INSTANCE_MEMORY_GB + 1)]) {
      expect(typeof parseInstanceMemoryLimit(bad), `"${bad}" should be refused`).toBe("string");
    }
  });

  it("shows no limit as an empty field", () => {
    expect(instanceMemoryLimitText(undefined)).toBe("");
    expect(instanceMemoryLimitText(0)).toBe("");
    expect(instanceMemoryLimitText(12)).toBe("12");
  });
});
