// What the guide and the template say a plugin can import has to be there.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { exportsOf } from "../../scripts/sdk.mjs";

const read = (path: string) => readFileSync(new URL(`../../../internal/${path}`, import.meta.url), "utf8");
const guide = read("admiralskill/PLUGINS.md");
const modules = await exportsOf();

const imports = (code: string) =>
  [...code.matchAll(/import (?:type )?\{([^}]*)\} from "([^"]+)"/g)].flatMap(([, names, from]) =>
    names!.split(",").map((n) => n.trim()).filter((n) => n && !n.startsWith("type ")).map((name) => ({ name: name.split(" as ")[0]!, from: from! })),
  );

describe("the guide", () => {
  const examples = [...guide.matchAll(/```tsx\n([\s\S]*?)```/g)].map((m) => m[1]!);
  it.each(examples.map((code, i) => [i, code] as const))("imports what there is in example %i", (_i, code) => {
    for (const { name, from } of imports(code)) expect(modules[from], `${name} from ${from}`).toContain(name);
  });

  it("names modules that there are", () => {
    for (const [, path] of guide.matchAll(/`"(fleet\/[a-zA-Z/]+)"`/g)) expect(Object.keys(modules)).toContain(path);
  });

  it("lists every function and component of the API", () => {
    expect(modules["fleet"]!.filter((name) => !new RegExp(`\\b${name}\\b`).test(guide))).toEqual([]);
  });
});

it("the template imports what there is", () => {
  const code = read("gui/plugins/template/index.tsx.tmpl");
  for (const { name, from } of imports(code)) expect(modules[from], `${name} from ${from}`).toContain(name);
});

it("every module the window shares is listed for the build", () => {
  const code = readFileSync(new URL("./modules.ts", import.meta.url), "utf8");
  const shared = [...code.matchAll(/"([a-z@/-]+)": [a-zA-Z]+[,\n ]/g)].map((m) => m[1]!).sort();
  expect(shared.length).toBeGreaterThan(8);
  expect(shared.filter((n) => !(n in modules))).toEqual([]);
  expect(Object.keys(modules).filter((n) => !n.startsWith("fleet/") && !shared.includes(n))).toEqual([]);
});
