import { expect, it } from "vitest";
import { following, resuming, sessionOf, startOver } from "./agentTab";

const id = "641dd9f8-f20e-45b8-8dcd-d8975f396512";
const other = "7e490260-e525-471b-8e17-10f8dc23e4bc";
const old = JSON.stringify({ prompt: "Go.", dir: "/srv" });
const arg = JSON.stringify({ prompt: "Go.", dir: "/srv", session: id });

it("only an agent's tab with an id has a conversation to go on with", () => {
  expect(sessionOf("agent", arg)).toBe(id);
  expect(sessionOf("agent", old)).toBeUndefined();
  expect(sessionOf("agent", undefined)).toBeUndefined();
  expect(sessionOf("agent", "not JSON")).toBeUndefined();
  expect(sessionOf("setup-agent", arg)).toBeUndefined();
});

it("starts over in another conversation, with the same prompt and folder", () => {
  const next = startOver(arg, "Claude Code");
  expect(JSON.parse(next)).toEqual({ prompt: "Go.", dir: "/srv", agent: "Claude Code", session: expect.stringMatching(/^[0-9a-f-]{36}$/) as string });
  expect(sessionOf("agent", next)).not.toBe(id);
  // A tab from before conversations were kept has one from then on.
  expect(sessionOf("agent", startOver(old, "Claude Code"))).toBeDefined();
});

it("a Codex tab has a conversation once Codex says which", () => {
  const fresh = startOver(arg, "Codex");
  expect(JSON.parse(fresh)).toEqual({ prompt: "Go.", dir: "/srv", agent: "Codex" });
  expect(sessionOf("agent", fresh)).toBeUndefined();
  const saved = following(fresh, other);
  expect(sessionOf("agent", saved)).toBe(other);
  // Its own agent goes on with it; another one starts over without its id.
  expect(JSON.parse(resuming(saved))).toEqual({ prompt: "Go.", dir: "/srv", agent: "Codex", session: other, resume: true });
  expect(JSON.parse(startOver(saved, "Codex"))).toEqual({ prompt: "Go.", dir: "/srv", agent: "Codex" });
  expect(JSON.parse(startOver(saved, "Claude Code"))).toMatchObject({ agent: "Claude Code", session: expect.not.stringMatching(other) as string });
});

it("keeps no id for an agent that has none", () => {
  expect(JSON.parse(startOver(arg, "Gemini"))).toEqual({ prompt: "Go.", dir: "/srv", agent: "Gemini" });
  expect(startOver("not JSON", "Claude Code")).toBe("not JSON");
});

it("resumes, and follows the agent to another conversation", () => {
  expect(JSON.parse(resuming(arg))).toEqual({ prompt: "Go.", dir: "/srv", session: id, resume: true });
  expect(sessionOf("agent", following(arg, other))).toBe(other);
  expect(following(arg, id)).toBe(arg);
  expect(sessionOf("agent", following(old, id))).toBe(id);
});
