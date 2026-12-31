// Refresh the offline GPU names with Node. No downloads at build or runtime.
//   curl -fsSL https://dri.freedesktop.org/libdrm/libdrm-2.4.134.tar.xz | tar -xJOf - libdrm-2.4.134/data/amdgpu.ids > /tmp/amdgpu.ids
//   curl -fsSL https://raw.githubusercontent.com/pciutils/pciids/2005988e3594662d73650891bc671209b7798558/pci.ids > /tmp/pci.ids
//   node generate.mjs /tmp/amdgpu.ids /tmp/pci.ids
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";

function lines(path, checksum) {
  const data = readFileSync(path);
  if (createHash("sha256").update(data).digest("hex") !== checksum) throw new Error("Unexpected data in " + path);
  return data.toString("utf8").split("\n");
}

const models = new Map();
// The same PCI device can represent several different retail products.
// libdrm identifies AMD GPUs by the pair (device, revision).
for (const line of lines(process.argv[2], "ffd2a8f1bfa755f4d90f537b4969fc4676f116e5af051ce2f18ef93a96d8beb6")) {
  const match = /^([0-9a-f]{4}),\s*([0-9a-f]{1,2}),\s*(.+)/i.exec(line);
  if (!match) continue;
  const key = ("1002:" + match[1] + ":" + match[2].padStart(2, "0")).toLowerCase();
  // libdrm stops at the first matching row, even when the file lists aliases.
  if (!models.has(key)) models.set(key, match[3].trim());
}

// Keep only GPU families. Skip subsystem lines and companion PCI functions.
const families = {
  "1002": /Radeon|FirePro|Instinct/,
  "10de": /GeForce|Quadro|RTX|Tesla|GRID|TITAN|\b[ABH]\d{2,3}\b/,
  "8086": /Graphics|\bArc\b|Iris|Data Center GPU/,
};
let vendor;
for (const line of lines(process.argv[3], "79ce058c34a37b3a08f6776c29c0130f6acf5094884c0cb77ffff6f065cbc6e6")) {
  if (/^[0-9a-f]{4} /.test(line)) vendor = line.slice(0, 4);
  const device = /^\t([0-9a-f]{4})  (.+)/.exec(line);
  if (!device || !families[vendor]?.test(device[2]) || /Audio|Bridge|USB|Port \d|Switch|SATA/i.test(device[2])) continue;
  // Prefer the product over a chip code such as "GB202 [GeForce RTX 5090]".
  const product = /\[([^\]]+)\]/.exec(device[2])?.[1];
  const name = product && families[vendor].test(product) ? product : device[2];
  models.set(vendor + ":" + device[1], name.trim());
}

const header = readFileSync(new URL("NOTICE", import.meta.url), "utf8");
const rows = [...models].map(([id, name]) => id + " " + name).sort();
writeFileSync(new URL("models.txt", import.meta.url), header + "\n" + rows.join("\n") + "\n");
