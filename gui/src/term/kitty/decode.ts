// Turns transmitted image data into pixels to draw.
import type { Decode, Picture } from "./images";

/** Pixels an image may have: 64 MiB of RGBA. */
const MAX_PIXELS = 16 << 20;

/** A PNG's size, from its header. */
export function pngSize(b: Uint8Array): { width: number; height: number } | undefined {
  const sig = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];
  if (b.length < 24 || sig.some((v, i) => b[i] !== v)) return undefined;
  const view = new DataView(b.buffer, b.byteOffset, b.byteLength);
  return { width: view.getUint32(16), height: view.getUint32(20) };
}

/** zlib data inflated, or an error past limit bytes. */
async function inflate(data: Uint8Array, limit: number): Promise<Uint8Array> {
  const reader = new Blob([data as BlobPart]).stream().pipeThrough(new DecompressionStream("deflate")).getReader();
  const parts: Uint8Array[] = [];
  let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.length;
    if (size > limit) {
      void reader.cancel();
      throw new Error("image too large");
    }
    parts.push(value);
  }
  const out = new Uint8Array(size);
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}

export const decodePicture: Decode = async (bytes, { f, s, v, z }) => {
  const raw = f === 100 ? MAX_PIXELS * 4 : s * v * (f === 24 ? 3 : 4);
  if (f !== 100 && s * v > MAX_PIXELS) throw new Error("image too large");
  const data = z ? await inflate(bytes, raw) : bytes;
  let bitmap: ImageBitmap;
  if (f === 100) {
    const size = pngSize(data);
    if (!size || !size.width || !size.height || size.width * size.height > MAX_PIXELS) throw new Error("not a PNG of a size to show");
    bitmap = await createImageBitmap(new Blob([data as BlobPart], { type: "image/png" }));
  } else {
    if (data.length < raw) throw new Error("image data too short");
    const rgba = new Uint8ClampedArray(s * v * 4);
    if (f === 32) rgba.set(data.subarray(0, raw));
    else {
      for (let i = 0, j = 0; j < raw; i += 4, j += 3) {
        rgba[i] = data[j]!;
        rgba[i + 1] = data[j + 1]!;
        rgba[i + 2] = data[j + 2]!;
        rgba[i + 3] = 255;
      }
    }
    bitmap = await createImageBitmap(new ImageData(rgba, s, v));
  }
  const picture: Picture = { source: bitmap, width: bitmap.width, height: bitmap.height, close: () => bitmap.close() };
  return picture;
};
