import { build } from "esbuild";
import { expect, it } from "vitest";
import { decode, original } from "./sourcemap";

it("finds where a bundle's code comes from", async () => {
  const source = "const a = 1;\n\nexport function boom(): never {\n  throw new Error(`no ${a}`);\n}\n";
  const { outputFiles } = await build({ stdin: { contents: source, sourcefile: "index.ts", loader: "ts" }, write: false, sourcemap: "external", outdir: "out", bundle: true, format: "esm" });
  const text = (end: string) => outputFiles.find((f) => f.path.endsWith(end))!.text;
  const map = JSON.parse(text(".map")) as { sources: string[]; mappings: string };
  const lines = text(".js").split("\n");
  const line = lines.findIndex((l) => l.includes("throw new Error"));
  const column = lines[line]!.indexOf("new Error");
  const decoded = decode(map.mappings);
  expect(original(map, decoded, line + 1, column + 1)).toBe("index.ts:4:9");
  expect(original(map, decoded, lines.length + 10, 1)).toBeUndefined();
});

it("reads large and negative numbers", () => {
  expect(decode("AAAA,gBAAgB;;ADAD")).toEqual([[[0, 0, 0, 0], [16, 0, 0, 16]], [], [[0, -1, 0, 15]]]);
});
