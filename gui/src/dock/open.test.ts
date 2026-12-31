import { beforeEach, expect, it, vi } from "vitest";
import { openApplication, openFiles, openQuestion } from "./open";

const { rpc, panel, daemon } = vi.hoisted(() => ({ rpc: vi.fn(), panel: vi.fn(), daemon: { gen: 1 } }));
vi.mock("../api/client", () => ({ rpc }));
vi.mock("../store/data", () => ({ data: () => ({ conn: daemon }) }));
vi.mock("./dock", () => ({ openPanel: panel }));

const answer = () => openQuestion("f", "review", "r", "verify", 2, "episode");
beforeEach(() => { vi.clearAllMocks(); daemon.gen = 1; });

it("opens Application in the requested group and follows the active instance", () => {
  openApplication({ into: "left" });
  expect(panel).toHaveBeenCalledExactlyOnceWith("application", {}, "Application", { into: "left" });
});

it("opens the file browser in the requested group without binding it to one instance", () => {
  openFiles({ into: "left" });
  expect(panel).toHaveBeenCalledExactlyOnceWith("files", {}, "File browser", { into: "left" });
});

it("resolves the specific run, round and episode before attaching its pane", async () => {
  const target = { instance: "shared", session: "shared~verify-2", pane: "%8", containerId: "c" };
  rpc.mockResolvedValueOnce(target);
  await answer();
  expect(rpc).toHaveBeenCalledExactlyOnceWith("ResolveWorkflowQuestion", { fleet: "f", runId: "r", stage: "verify", round: 2, questionId: "episode" });
  expect(panel).toHaveBeenCalledExactlyOnceWith("shell", expect.objectContaining({
    fleet: "f", instance: "shared", question: { ...target, questionId: "episode", workflow: "review", runId: "r", stage: "verify", round: 2 },
  }), "verify · shared");
});

it("opens run detail for expired episodes and older daemons", async () => {
  rpc.mockResolvedValueOnce({}).mockRejectedValueOnce(new Error("unimplemented"));
  await answer();
  await answer();
  expect(panel).toHaveBeenCalledTimes(2);
  for (const [kind, params] of panel.mock.calls) {
    expect(kind).toBe("runs");
    expect(params).toMatchObject({ fleet: "f", workflow: "review", run: "r" });
  }
});

it("drops a late response if the user switched daemons", async () => {
  rpc.mockImplementationOnce(() => { daemon.gen++; return Promise.resolve({}); });
  await answer();
  expect(panel).not.toHaveBeenCalled();
});
