import { beforeEach, expect, it, vi } from "vitest";
import { BridgeError } from "../api/client";
import { deleteDesktop, listDesktopEnvironments, openDesktop, renameDesktop } from "./desktops";

const { daemon, rpc, panel, findPanel, close, prompt, confirm, notify } = vi.hoisted(() => ({
  daemon: { gen: 1 }, rpc: vi.fn(), panel: vi.fn(), findPanel: vi.fn(), close: vi.fn(), prompt: vi.fn(), confirm: vi.fn(), notify: vi.fn(),
}));
vi.mock("../api/client", async (original) => ({ ...await original<typeof import("../api/client")>(), rpc }));
vi.mock("../store/data", () => ({ data: () => ({ conn: daemon, runtime: { "f/i": { desktops: [one, two] } } }) }));
vi.mock("../store/ui", () => ({ notify, attempt: (fn: () => Promise<void>) => fn() }));
vi.mock("../dock/dock", () => ({ openPanel: panel, findPanel, requestClose: close }));
vi.mock("../ui/overlay", () => ({ prompt, confirm }));

const ref = { fleet: "f", instance: "i" };
const one = { id: "1", name: "design", environment: "kde", environmentName: "KDE Plasma" };
const two = { ...one, id: "2", name: "code" };
beforeEach(() => { vi.resetAllMocks(); daemon.gen = 1; });

it("probes the target instance and explains unsupported daemons", async () => {
  rpc.mockRejectedValueOnce(new BridgeError("Unimplemented", "unknown method"));
  await expect(listDesktopEnvironments(ref)).rejects.toThrow("Update the Fleet daemon");
  expect(rpc).toHaveBeenCalledExactlyOnceWith("ListDesktopEnvironments", ref, { timeoutMs: 60_000 });
  rpc.mockRejectedValueOnce(new BridgeError("Unavailable", "Instance is gone"));
  await expect(listDesktopEnvironments(ref)).rejects.toThrow("Instance is gone");
});

it("reattaches by stable id without creating a session, even after a rename", () => {
  openDesktop(ref, one, { into: "left" });
  openDesktop(ref, { ...one, name: "renamed" });
  openDesktop(ref, two);
  expect(panel.mock.calls).toEqual([
    ["desktop", { ...ref, desktop: one.id }, "design · i", { into: "left" }],
    ["desktop", { ...ref, desktop: one.id }, "renamed · i", undefined],
    ["desktop", { ...ref, desktop: two.id }, "code · i", undefined],
  ]);
  expect(rpc).not.toHaveBeenCalled();
});

it("checks live names during a rename and targets only the selected desktop", async () => {
  prompt.mockImplementationOnce(async ({ validate, run }) => {
    expect(validate(one.name)).toBe("");
    expect(validate(two.name)).toMatch(/already exists/);
    await run(one.name);
    await run("new");
  });
  await renameDesktop(ref, one);
  expect(rpc).toHaveBeenCalledExactlyOnceWith("RenameDesktop", { ...ref, id: one.id, name: "new" }, { timeoutMs: 60_000 });
  expect(close).not.toHaveBeenCalled();
});

it("requires confirmation and closes only the stopped desktop's tab", async () => {
  findPanel.mockReturnValue({ id: "tab-2" });
  confirm.mockResolvedValueOnce(false).mockResolvedValueOnce(true);
  await deleteDesktop(ref, two);
  expect(rpc).not.toHaveBeenCalled();
  await deleteDesktop(ref, two);
  expect(rpc).toHaveBeenCalledExactlyOnceWith("StopDesktop", { ...ref, id: two.id }, { timeoutMs: 60_000 });
  expect(findPanel).toHaveBeenCalledExactlyOnceWith("desktop", { ...ref, desktop: two.id });
  expect(close).toHaveBeenCalledExactlyOnceWith("tab-2");
});

it("ignores confirmations and replies from a previous daemon", async () => {
  confirm.mockImplementationOnce(async () => { daemon.gen++; return true; });
  await deleteDesktop(ref, one);
  expect(rpc).not.toHaveBeenCalled();
  confirm.mockResolvedValueOnce(true);
  rpc.mockImplementationOnce(async () => { daemon.gen++; });
  await deleteDesktop(ref, one);
  expect(findPanel).not.toHaveBeenCalled();
  expect(notify).not.toHaveBeenCalled();
});
