import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import type { KubeCluster } from "../api/proto.gen";
import { ALL_FIELDS, defaultName, fieldSource, fieldText, formatToleration, parseField, parseToleration, PICKED } from "./kubeFields";

const field = (path: string) => ALL_FIELDS.find((f) => f.path === path)!;

describe("cluster fields", () => {
  it("cover every field a client sets", () => {
    const proto = readFileSync(new URL("../api/proto.gen.ts", import.meta.url), "utf8");
    const keys = (name: string) => [...new RegExp(`export interface ${name} \\{([^}]*)\\}`).exec(proto)![1]!.matchAll(/^\s+(\w+)\??:/gm)].map((m) => m[1]!);
    const nested: Record<string, string> = { cacheSizes: "KubeCacheSizes", serviceImages: "KubeServiceImages", resources: "KubeResources", image: "KubeImageSettings" };
    const managed = ["id", "server", "clusterUid", "createdAt", "updatedAt", "verifiedAt", "revision"];
    const want = keys("KubeCluster")
      .filter((k) => !managed.includes(k))
      .flatMap((k) => (nested[k] ? keys(nested[k]).map((s) => `${k}.${s}`) : [k]));
    expect([...ALL_FIELDS.map((f) => f.path), ...PICKED].sort()).toEqual(want.sort());
  });
  it("reads and writes each kind", () => {
    const c = { kubeconfigPaths: ["/a", "/b"], autoExpandDisk: false, nodeSelector: { b: "2", a: "1" }, automationMaxPerAgent: 0, maxInstances: 0, image: { pullSecrets: ["x", "y"] } } as unknown as KubeCluster;
    expect(fieldText(field("kubeconfigPaths"), c)).toBe("/a:/b");
    expect(fieldText(field("autoExpandDisk"), c)).toBe("off");
    expect(fieldText(field("blockMetadata"), c)).toBe("");
    expect(fieldText(field("nodeSelector"), c)).toBe("a=1, b=2");
    expect(fieldText(field("automationMaxPerAgent"), c)).toBe("0");
    expect(fieldText(field("maxInstances"), c)).toBe("");
    expect(fieldText(field("image.pullSecrets"), c)).toBe("x, y");
    expect(parseField(field("kubeconfigPaths"), " /a : /b ")).toEqual(["/a", "/b"]);
    expect(parseField(field("nodeSelector"), "a=1, b=2")).toEqual({ a: "1", b: "2" });
    expect(() => parseField(field("nodeSelector"), "a")).toThrow(/key=value/);
    expect(parseField(field("automationMaxPerAgent"), "")).toBeUndefined();
    expect(parseField(field("automationMaxPerAgent"), "0")).toBe(0);
    expect(() => parseField(field("maxInstances"), "x")).toThrow(/whole number/);
    expect(parseField(field("autoExpandDisk"), "")).toBeUndefined();
    expect(parseField(field("podOverridesYaml"), " a: 1 ")).toBe("a: 1\n");
    expect(parseField(field("cloneMethod"), "auto")).toBeUndefined();
    expect(() => parseField(field("cloneMethod"), "x")).toThrow(/one of/);
    expect(fieldSource("cacheSizes.debcache", "1Gi")).toEqual({ cacheSizes: { debcache: "1Gi" } });
    expect(fieldSource("a", undefined)).toEqual({});
  });
  it("writes tolerations like the TUI", () => {
    for (const s of ["key", "key=value", "*", "key=value:NoSchedule@30", "key:NoExecute"]) expect(formatToleration(parseToleration(s))).toBe(s);
    expect(() => parseToleration("a@x")).toThrow(/seconds/);
    expect(() => parseToleration("=x")).toThrow(/a key/);
  });
  it("names new connections", () => {
    expect(defaultName("kind", "fleet", [])).toBe("kind");
    expect(defaultName("kind", "fleet", ["KIND"])).toBe("kind/fleet");
    expect(defaultName("kind", "fleet", ["kind", "kind/fleet"])).toBe("");
    expect(new TextEncoder().encode(defaultName("x".repeat(80), "f", []))).toHaveLength(63);
  });
});
