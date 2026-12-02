import { describe, expect, it } from "vitest";
import { KittyImages, parseCommand, type Format, type Picture } from "./images";

function store() {
  const decoded: { bytes: string; format: Format }[] = [];
  const closed: number[] = [];
  let changes = 0;
  const images = new KittyImages(
    async (bytes, format) => {
      decoded.push({ bytes: new TextDecoder().decode(bytes), format });
      const picture: Picture = { source: {} as CanvasImageSource, width: 20, height: 10, close: () => closed.push(decoded.length) };
      return picture;
    },
    () => changes++,
  );
  return { images, decoded, closed, changes: () => changes };
}

const settle = () => new Promise((r) => setTimeout(r, 0));
const b64 = (s: string) => btoa(s);

describe("parseCommand", () => {
  it("reads the keys and the payload", () => {
    const c = parseCommand("Ga=T,i=7,U=1;QUJD")!;
    expect(Object.fromEntries(c.keys)).toEqual({ a: "T", i: "7", U: "1" });
    expect(c.payload).toBe("QUJD");
  });

  it("is not a graphics command without G", () => {
    expect(parseCommand("Xa=T")).toBeUndefined();
  });
});

describe("KittyImages", () => {
  it("keeps an image transmitted with a virtual placement, as Codex sends it", async () => {
    const s = store();
    s.images.command(`Ga=T,t=d,f=100,c=12,r=4,q=2,i=8388865,U=1,m=0,C=1;${b64("png")}`);
    await settle();
    const img = s.images.get(8388865)!;
    expect(img.picture?.width).toBe(20);
    expect(s.images.placement(img)).toEqual({ cols: 12, rows: 4 });
    expect(s.decoded).toEqual([{ bytes: "png", format: { f: 100, s: 0, v: 0, z: false } }]);
  });

  it("joins the chunks of a transmission", async () => {
    const s = store();
    const data = b64("a long image");
    s.images.command(`Ga=T,f=100,i=3,U=1,c=2,r=1,m=1;${data.slice(0, 4)}`);
    s.images.command(`Gm=1,q=2;${data.slice(4, 8)}`);
    s.images.command(`Gm=0;${data.slice(8)}`);
    await settle();
    expect(s.decoded.map((d) => d.bytes)).toEqual(["a long image"]);
    expect(s.images.get(3)?.picture).toBeDefined();
  });

  it("never reads a file, temporary file or shared memory", async () => {
    const s = store();
    for (const t of ["f", "t", "s"]) s.images.command(`Ga=T,t=${t},f=100,i=4,U=1;${b64("/etc/passwd")}`);
    await settle();
    expect(s.decoded).toEqual([]);
    expect(s.images.size).toBe(0);
  });

  it("shows no image without an id", async () => {
    const s = store();
    s.images.command(`Ga=T,f=100,I=5;${b64("png")}`);
    await settle();
    expect(s.images.size).toBe(0);
  });

  it("places a transmitted image virtually, and only virtually", async () => {
    const s = store();
    s.images.command(`Ga=t,f=100,i=9;${b64("png")}`);
    await settle();
    s.images.command("Ga=p,i=9,c=3,r=2");
    expect(s.images.placement(s.images.get(9)!)).toBeUndefined();
    s.images.command("Ga=p,U=1,i=9,c=3,r=2");
    expect(s.images.placement(s.images.get(9)!)).toEqual({ cols: 3, rows: 2 });
  });

  it("deletes by id: placements with i, the image too with I", async () => {
    const s = store();
    s.images.command(`Ga=T,f=100,i=1,U=1,c=1,r=1;${b64("one")}`);
    s.images.command(`Ga=T,f=100,i=2,U=1,c=1,r=1;${b64("two")}`);
    await settle();
    s.images.command("Ga=d,d=i,i=1");
    expect(s.images.get(1)?.placements.size).toBe(0);
    expect(s.images.get(1)?.picture).toBeDefined();
    s.images.command("Ga=d,d=I,i=2,q=2");
    expect(s.images.get(2)).toBeUndefined();
    expect(s.closed.length).toBe(1);
    // a, which is what is on the screen, leaves virtual placements alone.
    s.images.command("Ga=d,d=A");
    expect(s.images.get(1)).toBeDefined();
  });

  it("replaces an image sent again under its id, dropping a late decode", async () => {
    const s = store();
    s.images.command(`Ga=T,f=100,i=6,U=1,c=1,r=1;${b64("first")}`);
    s.images.command(`Ga=T,f=100,i=6,U=1,c=2,r=2;${b64("second")}`);
    await settle();
    expect(s.images.placement(s.images.get(6)!)).toEqual({ cols: 2, rows: 2 });
    expect(s.closed.length).toBe(1);
    expect(s.images.size).toBe(1);
  });

  it("checks the size of raw pixels", async () => {
    const s = store();
    s.images.command(`Ga=T,f=32,i=1;${b64("rgba")}`);
    s.images.command(`Ga=T,f=32,s=20000,v=1,i=2;${b64("rgba")}`);
    s.images.command(`Ga=T,f=24,s=2,v=1,o=z,i=3;${b64("rgb")}`);
    await settle();
    expect(s.decoded.map((d) => d.format)).toEqual([{ f: 24, s: 2, v: 1, z: true }]);
  });

  it("keeps the newest images past its limit", async () => {
    const s = store();
    for (let i = 1; i <= 130; i++) s.images.command(`Ga=t,f=100,i=${i};${b64("png")}`);
    await settle();
    expect(s.images.size).toBe(128);
    expect(s.images.get(1)).toBeUndefined();
    expect(s.images.get(130)).toBeDefined();
  });
});
