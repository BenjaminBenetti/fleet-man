import { describe, expect, it } from "vitest";
import { search } from "./search";

const item = (title: string, group = "", words = "") => ({ title, group, words });
const titles = (query: string, items: ReturnType<typeof item>[]) => search(items, query, 10).map((x) => x.title);

describe("search", () => {
  const items = [
    item("Daemon logs", "Help"),
    item("alpha", "demo"),
    item("alpha · Logs", "demo", "output"),
    item("alpha-2", "demo"),
    item("beta", "other"),
    item("beta · Logs", "other", "output"),
    item("beta · Open pull request", "other", "pr github"),
  ];
  it("wants every word, in any order", () => {
    expect(titles("logs beta", items)).toEqual(["beta · Logs"]);
    expect(titles("beta logs", items)).toEqual(["beta · Logs"]);
    expect(titles("beta nothing", items)).toEqual([]);
  });
  it("finds an action of any instance, in the order given", () => {
    expect(titles("logs", items)).toEqual(["Daemon logs", "alpha · Logs", "beta · Logs"]);
  });
  it("puts the whole title first", () => {
    expect(titles("alpha", [...items].reverse())[0]).toBe("alpha");
  });
  it("finds by fleet and by other words, after titles", () => {
    expect(titles("other", items)).toEqual(["beta", "beta · Logs", "beta · Open pull request"]);
    expect(titles("pr beta", items)).toEqual(["beta · Open pull request"]);
  });
  it("ranks the start of a word over its middle", () => {
    expect(titles("og", [item("blog"), item("x og")])).toEqual(["x og", "blog"]);
  });
});
