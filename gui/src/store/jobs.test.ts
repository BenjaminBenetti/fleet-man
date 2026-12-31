import { beforeEach, expect, it, vi } from "vitest";
import { clearJobs, createDesktopJob, useJobs } from "./jobs";

const { rpcStream } = vi.hoisted(() => ({ rpcStream: vi.fn() }));
vi.mock("../api/client", async (original) => ({ ...await original<typeof import("../api/client")>(), rpcStream }));
vi.mock("./data", () => ({ onSwitch: vi.fn() }));

const ref = { fleet: "f", instance: "i" };
const xfce = { id: "xfce", name: "Xfce", installed: false, canRequestAccelerator: false, unavailableReason: "" };
const session = { id: "first", name: "xfce-1", environment: "xfce", environmentName: "Xfce" };
const jobs = () => useJobs.getState().jobs;

function start(name = "") {
  let finish!: () => void;
  let fail!: (e: Error) => void;
  const done = new Promise<void>((resolve, reject) => { finish = resolve; fail = reject; });
  const cancel = vi.fn(finish);
  rpcStream.mockReturnValueOnce({ done, cancel });
  const progress = vi.fn();
  const controller = new AbortController();
  const result = createDesktopJob(ref, xfce, name, progress, controller.signal);
  const event = rpcStream.mock.calls.at(-1)![2];
  return { finish, fail, event, cancel, progress, controller, result };
}

beforeEach(() => {
  vi.resetAllMocks();
  useJobs.setState({ jobs: [] });
});

it("streams independent progress for simultaneous requests and lets the daemon assign blank names", async () => {
  const a = start("  ");
  const b = start("  second  ");
  expect(rpcStream).toHaveBeenNthCalledWith(1, "CreateDesktop", { ...ref, name: "", environment: "xfce" }, expect.any(Function));
  expect(rpcStream).toHaveBeenNthCalledWith(2, "CreateDesktop", { ...ref, name: "second", environment: "xfce" }, expect.any(Function));
  a.event({ step: "Installing packages" });
  b.event({ step: "Waiting" });
  expect(a.progress).toHaveBeenCalledExactlyOnceWith("Installing packages", false);
  expect(jobs().map((j) => j.step)).toEqual(["Waiting", "Installing packages"]);
  a.event({ ready: session });
  a.finish();
  await expect(a.result).resolves.toEqual(session);
  expect(jobs().map((j) => j.state)).toEqual(["running", "done"]);
  expect(jobs()[1]?.title).toContain(session.name);
  clearJobs();
  expect(jobs()).toHaveLength(1);
  const second = { ...session, id: "next", name: "second" };
  b.event({ ready: second });
  b.finish();
  await expect(b.result).resolves.toEqual(second);
  expect(jobs()[0]).toMatchObject({ state: "done", desktop: true });
});

it("keeps every in-flight desktop even when more launches exceed the history limit", async () => {
  const pending = Array.from({ length: 64 }, () => start());
  expect(jobs()).toHaveLength(pending.length);
  for (const request of pending) request.controller.abort();
  await Promise.all(pending.map((request) => request.result));
  expect(jobs()).toHaveLength(60);
});

it("handles cancellation without opening a desktop or reporting an error", async () => {
  const a = start();
  a.controller.abort();
  expect(a.cancel).toHaveBeenCalledOnce();
  await expect(a.result).resolves.toBeUndefined();
  expect(jobs()[0]?.state).toBe("canceled");
});

it("keeps tracking a detached launch when cancellation is no longer possible", async () => {
  const a = start();
  a.event({ step: "Starting Xfce", launching: true });
  expect(a.progress).toHaveBeenCalledExactlyOnceWith("Starting Xfce", true);
  a.controller.abort();
  expect(a.cancel).not.toHaveBeenCalled();
  a.event({ ready: session });
  a.finish();
  await expect(a.result).resolves.toEqual(session);
  expect(jobs()[0]?.state).toBe("done");
});

it("keeps install failures in Activity and treats a missing ready event as a failure", async () => {
  const a = start();
  a.fail(new Error("Package unavailable"));
  await expect(a.result).rejects.toThrow("Package unavailable");
  expect(jobs()[0]).toMatchObject({ state: "failed", log: [{ text: "Package unavailable", level: "LOG_LEVEL_ERROR" }] });
  const b = start();
  b.finish();
  await expect(b.result).rejects.toThrow("before the desktop was ready");
  expect(jobs()[0]?.state).toBe("failed");
});
