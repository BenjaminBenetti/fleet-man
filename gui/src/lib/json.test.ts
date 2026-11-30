import { expect, it } from "vitest";
import { parseExact } from "./json";

it("keeps numbers as written", () => {
  const text = '{"id":12345678901234567890,"n":[1,1.50,-0,1e400],"s":"9007199254740993","x":null}';
  expect(JSON.stringify(parseExact(text))).toBe(text);
  expect((parseExact('{"round":3}') as { round: number }).round).toBe(3);
});
