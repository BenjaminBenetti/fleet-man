import { expect, it } from "vitest";
import { shellCommand } from "./shell";

it("runs a shell in the selected container by id", () => {
  expect(shellCommand({ dockerId: "a".repeat(64) })).toEqual(["docker", "exec", "-it", "--", "a".repeat(64), "sh"]);
});

it("keeps a Kubernetes target in its context, namespace and pod without shell interpolation", () => {
  const target = { context: "two words; $PATH", namespace: "team", pod: "api-1", container: "api" };
  expect(shellCommand(target)).toEqual(["kubectl", "--context=two words; $PATH", "--namespace=team", "exec", "-it", "--container=api", "pod/api-1", "--", "sh"]);
});
