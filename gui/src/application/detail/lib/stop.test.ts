import { expect, it } from "vitest";
import type { AppEdge, AppNode } from "../../model";
import { stopMessage } from "./stop";

const db: AppNode = { id: "db", name: "db", status: "running", group: "g", kind: "database" };
const edge: AppEdge = { id: "e", from: "api", to: "db", source: "traces", rps: 0.1 };
const message = (edges: AppEdge[], workload = false) => stopMessage(db, edges, (id) => id, workload);

it("names live callers once and retains workload and Compose warnings", () => {
  expect(message([edge, edge], true)).toMatch(/^api calls it, and its calls will fail.*scale the workload to zero pods/);
  expect(message([edge, { ...edge, from: "worker" }, { ...edge, from: "web", source: "declared" }]))
    .toBe("api and worker call it, and their calls will fail. web depends on db in Compose.");
});

it("open, idle, outgoing and telemetry connections are not live callers", () => {
  expect(message([{ ...edge, source: "sockets" }, { ...edge, rps: 0 }, { ...edge, rps: undefined },
    { ...edge, to: "web" }, { ...edge, plumbing: true }])).toBe("This will stop the container.");
});
