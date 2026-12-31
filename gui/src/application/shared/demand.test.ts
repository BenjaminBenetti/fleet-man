import { describe, expect, it } from "vitest";
import { demand } from "./demand";

describe("demand", () => {
  it("adds rates and weighs failures by them", () => expect(demand([{ rps: 9, errors: 0 }, { rps: 1, errors: 0.5 }, {}])).toEqual({ rps: 10, errors: 0.05 }));
  it("is unknown when no line has a rate", () => expect(demand([{}, {}])).toBeUndefined());
  it("has no failures without calls", () => expect(demand([{ rps: 0, errors: 0 }])).toEqual({ rps: 0, errors: 0 }));

  it("counts only measured traffic, excluding telemetry itself", () => {
    expect(demand([
      { source: "traces", rps: 7, errors: 0.2 },
      { source: "traces", plumbing: true, rps: 9, errors: 1 },
      { source: "sockets", rps: 1 },
      { source: "declared", rps: 1 },
    ])).toEqual({ rps: 7, errors: 0.2 });
  });
  it("does not assume all calls succeeded when the failure share was omitted", () => {
    expect(demand([{ rps: 1 }, { rps: 2, errors: 0.5 }])).toEqual({ rps: 3 });
    expect(demand([{ rps: 0 }])).toEqual({ rps: 0 });
  });
  it("does not invent weights when a rate is missing", () => {
    expect(demand([{ errors: 0.4 }])).toEqual({ errors: 0.4 });
    expect(demand([{ errors: 0.4 }, { rps: 2, errors: 0 }])).toBeUndefined();
  });
});
