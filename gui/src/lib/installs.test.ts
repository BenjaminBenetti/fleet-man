import { describe, expect, it } from "vitest";
import { requirementsMet } from "./installs";

describe("requirementsMet", () => {
  it("waits for the first check", () => {
    expect(requirementsMet(undefined)).toBe(false);
  });

  it("asks only the required tools to work", () => {
    expect(requirementsMet([{ required: true, found: true }, { required: false, found: false }, { found: false }])).toBe(true);
    expect(requirementsMet([{ required: true, found: true }, { required: true, found: false }])).toBe(false);
  });

  it("lets a machine with nothing to require start", () => {
    expect(requirementsMet([])).toBe(true);
  });
});
