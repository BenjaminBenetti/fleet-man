import { readFileSync } from "node:fs";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { BRANDS } from "./brands";
import { NodeIcon } from "./marks";
import { letters, markOf, nameOf, tileOf } from "./products";

describe("product marks", () => {
  it.each(["mysql", "docker", "elastic", "elasticsearch", "kibana"])("shows %s as a letter tile", (id) => {
    expect(markOf(id)).toBeUndefined();
    expect(tileOf(id)).toHaveLength(2);
  });

  it("uses a mark for every catalogue entry except the reviewed letter tiles", () => {
    const catalogue = new URL("../../../../internal/appview/catalogue.json", import.meta.url);
    const { products, runtimes } = JSON.parse(readFileSync(catalogue, "utf8")) as Record<"products" | "runtimes", { id: string }[]>;
    // Recheck new IDs against Simple Icons before adding them to this list.
    const tiles = `
      pgbouncer mysql sqlserver oracle yugabytedb weaviate chroma valkey
      dragonfly keydb memcached redpanda activemq emqx nsq elasticmq
      zookeeper apisix varnish elasticsearch typesense seaweedfs garage zipkin
      vector signoz exporter dex zitadel oauth2-proxy openldap mailpit
      mailhog maildev smtp4dev localstack moto dynamodb-local azurite cosmos-emulator
      servicebus-emulator fake-gcs wiremock mockserver pgadmin mongo-express redis-commander redisinsight
      kafka-ui redpanda-console kibana postgrest schema-registry registry golang-migrate aws-cli
    `.trim().split(/\s+/);
    const ids = [...products, ...runtimes].map((p) => p.id);
    expect(ids.filter((id) => !markOf(id)).sort()).toEqual(tiles.sort());
    for (const id of tiles) expect(tileOf(id), id).toHaveLength(2);
    const used = new Set(ids.map(markOf));
    expect(Object.keys(BRANDS).filter((slug) => !used.has(BRANDS[slug]))).toEqual([]);
  });

  it("draws the Jaeger artwork even when there is also a runtime", () => {
    const svg = renderToStaticMarkup(createElement(NodeIcon, {
      n: { id: "a", name: "tracing", kind: "observability", status: "running", product: "jaeger", runtime: "go" },
    }));
    expect(svg).toContain(`d="${BRANDS["jaeger"]}"`);
    expect(svg).not.toContain("av-letters");
  });

  it("resolves marks whose names differ from the product id", () => {
    expect(markOf("cassandra")).toBe(BRANDS["apachecassandra"]);
    expect(markOf("minio-mc")).toBe(markOf("minio"));
    expect(markOf("gcloud-emulators")).toBe(BRANDS["googlecloud"]);
  });

  it("uses the same glyph for both Node.js ids", () => {
    expect(markOf("nodejs")).toMatch(/^M/i);
    expect(markOf("node")).toBe(markOf("nodejs"));
  });
  it("treats unfamiliar ids as names", () => {
    expect(nameOf("next-database")).toBe("Next-database");
    expect(tileOf("next-database")).toBe("ND");
    expect(markOf("constructor")).toBeUndefined();
    expect(letters("")).toBe("?");
  });
});
