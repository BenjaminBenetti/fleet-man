// Builds the Electron app into dist/: main.cjs, preload.cjs, renderer/.
import { build as esbuild } from "esbuild";
import { rm, mkdir, writeFile } from "node:fs/promises";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { build as vite } from "vite";
import { writeSDK } from "./sdk.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
process.chdir(root);

await rm("dist", { recursive: true, force: true });
await mkdir("dist", { recursive: true });
await vite({ root, logLevel: "warn" });
await esbuild({
  entryPoints: { main: "electron/main.ts", preload: "electron/preload.ts" },
  outdir: "dist",
  outExtension: { ".js": ".cjs" },
  bundle: true,
  platform: "node",
  format: "cjs",
  target: "node22",
  external: ["electron"],
  minify: true,
  legalComments: "none",
});
await writeSDK();
await writeFile("dist/package.json", JSON.stringify({ name: "fleet-gui", productName: "Fleet", main: "main.cjs" }) + "\n");
