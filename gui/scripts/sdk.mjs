// Writes what plugins are written by into dist/sdk: the window's source, what
// can be imported, and what there is to typecheck with. `fleet` adds the guide
// and the .proto files, and puts it all in ~/.fleet/plugins/.sdk.
import { build } from "esbuild";
import { cp, mkdir, readFile, writeFile } from "node:fs/promises";
import { glob } from "node:fs/promises";

/** The packages whose modules the window shares (src/plugin/modules.ts). */
const SHARED = ["react", "react/jsx-runtime", "react-dom", "react-dom/client", "lucide-react", "zustand", "zustand/react/shallow", "@xyflow/react", "yaml"];
const PRIVATE = /\.test\.|^src\/main\.tsx$|^src\/plugin\/modules\.ts$/;
const NAME = /^[A-Za-z_$][\w$]*$/;

/** What each module exports, by the name it is imported by. */
export async function exportsOf() {
  const files = [];
  for await (const f of glob("src/**/*.{ts,tsx}")) if (!PRIVATE.test(f.replaceAll("\\", "/"))) files.push(f.replaceAll("\\", "/"));
  const { metafile } = await build({ entryPoints: files, outdir: "out", outbase: "src", write: false, bundle: false, metafile: true, format: "esm", jsx: "automatic" });
  const out = {};
  for (const [path, o] of Object.entries(metafile.outputs)) {
    if (path.endsWith(".js")) out[`fleet/${path.slice("out/".length, -".js".length)}`] = o.exports.sort();
  }
  out["fleet"] = out["fleet/plugin/api"];
  for (const name of SHARED) {
    const names = Object.keys(await import(name));
    out[name] = names.filter((n) => NAME.test(n)).sort();
    if (out[name].length === 0) throw new Error(`${name} exports nothing`);
  }
  return Object.fromEntries(Object.entries(out).sort(([a], [b]) => (a < b ? -1 : 1)));
}

export async function writeSDK() {
  await mkdir("dist/sdk", { recursive: true });
  await cp("src", "dist/sdk/src", { recursive: true, filter: (f) => !/\.test\./.test(f) });
  await writeFile("dist/sdk/exports.json", JSON.stringify(await exportsOf()) + "\n");
  const { dependencies: d, devDependencies: dev } = JSON.parse(await readFile("package.json", "utf8"));
  const types = Object.fromEntries(Object.entries({ ...d, ...dev }).filter(([name]) => (name in d && !name.startsWith("@fontsource")) || name.startsWith("@types/") || name === "typescript"));
  await writeFile("dist/sdk/package.json", JSON.stringify({ name: "fleet-plugin-sdk", private: true, type: "module", dependencies: types }, null, 2) + "\n");
  const { compilerOptions: c } = JSON.parse(await readFile("tsconfig.json", "utf8"));
  const { noUnusedLocals: _l, noUnusedParameters: _p, ...options } = c;
  const paths = { "fleet": ["./src/plugin/api.tsx"], "fleet/*": ["./src/*"], "*": ["./node_modules/@types/*", "./node_modules/*"] };
  await writeFile("dist/sdk/tsconfig.json", JSON.stringify({ compilerOptions: { ...options, types: ["node"], typeRoots: ["./node_modules/@types"], paths }, files: ["./plugin.d.ts"] }, null, 2) + "\n");
  await writeFile("dist/sdk/plugin.d.ts", ["module.css", "css", "svg", "png", "jpg", "jpeg", "gif", "webp", "woff2", "mp3", "wav", "md", "txt", "html"].map((x) => `declare module "*.${x}" {\n  const ${x === "module.css" ? "names: Record<string, string>" : "value: string"};\n  export default ${x === "module.css" ? "names" : "value"};\n}\n`).join(""));
}
