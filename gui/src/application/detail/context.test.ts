import { describe, expect, it } from "vitest";
import { APP } from "../../../test/application/shop";
import { huesOf, namesOf } from "./context";

describe("the colours of the services", () => {
  const hues = huesOf(APP);
  it("gives a strong one to the user's own code and a pale one to what it calls", () => {
    expect(hues.get("storefront/api")).toMatch(/hue-[1-5]\)/);
    for (const id of ["storefront/postgres", "storefront/gateway", "customers-db"]) expect(hues.get(id)).toMatch(/store-[1-4]\)/);
    expect(hues.get("platform/mailpit")).toBe("var(--av-hue-0)");
  });
  it("tells apart the services that are seen together in traces", () => {
    const checkout = ["storefront/api", "storefront/orders", "storefront/order-worker", "payments/payments-api", "payments/fraud-check"].map((id) => hues.get(id));
    expect(new Set(checkout).size).toBe(5);
    const search = ["storefront/web", "storefront/api", "search/search-api"].map((id) => hues.get(id));
    expect(new Set(search).size).toBe(3);
  });
  it("keeps the colour of a service when others come and go", () => {
    const without = { ...APP, nodes: APP.nodes.filter((n) => n.id !== "storefront/web") };
    const after = huesOf(without, hues);
    for (const n of without.nodes) expect(after.get(n.id)).toBe(hues.get(n.id));
  });
  it("gives a colour to one that turns out to be the user's own", () => {
    const corrected = { ...APP, nodes: APP.nodes.map((n) => (n.id === "storefront/redis" ? { ...n, product: undefined, kind: "service" as const } : n)) };
    expect(huesOf(corrected, hues).get("storefront/redis")).toMatch(/hue-[1-5]\)/);
  });
});


describe("combined service names", () => {
  it("disambiguates the same service in different projects", () => {
    const names = namesOf({
      groups: [{ id: "a", name: "one", kind: "compose" }, { id: "b", name: "two", kind: "compose" }],
      nodes: [
        { id: "a1", name: "api", group: "a", kind: "service", status: "running" },
        { id: "a2", name: "db", group: "a", kind: "database", status: "running" },
        { id: "b1", name: "api", group: "b", kind: "service", status: "running" },
      ],
      edges: [],
    });
    expect([...names.values()]).toEqual(["one/api", "db", "two/api"]);
  });
});
