import { expect, it } from "vitest";
import { shellCommand } from "./shell";

it("runs a shell in the selected container by id", () => {
  expect(shellCommand({ dockerId: "a".repeat(64) })).toEqual(["docker", "exec", "-it", "--", "a".repeat(64), "sh"]);
});

it("uses the detected rootless socket when the Docker CLI has no endpoint configured", () => {
  const target = { dockerId: "b".repeat(64), dockerSocket: "runtime" };
  const argv = shellCommand(target);
  expect(argv.slice(0, 2)).toEqual(["sh", "-c"]);
  expect(argv[2]).toContain("XDG_RUNTIME_DIR");
  expect(argv[2]).toContain("docker --host=");
  expect(argv[2]).not.toContain(target.dockerId);
  expect(argv.at(-1)).toBe(target.dockerId);
});

it("only constructs local Docker endpoints from known socket kinds", () => {
  const cmd = (dockerSocket: string) => shellCommand({ dockerId: "a".repeat(64), dockerSocket });
  expect(cmd("host")[1]).toBe("--host=unix:///var/run/docker-host.sock");
  expect(cmd("podman")[1]).toBe("--host=unix:///run/podman/podman.sock");
  expect(cmd("runtime-podman")[2]).toContain("$dir/podman/podman.sock");
  expect(cmd("home")[2]).toContain("$HOME/.docker/run/docker.sock");
  expect(cmd("ssh://elsewhere")).toEqual(cmd(""));
});

it("keeps a Kubernetes target in its context, namespace and pod without shell interpolation", () => {
  const target = { context: "two words; $PATH", namespace: "team", pod: "api-1", container: "api" };
  expect(shellCommand(target)).toEqual(["kubectl", "--context=two words; $PATH", "--namespace=team", "exec", "-it", "--container=api", "pod/api-1", "--", "sh"]);
});

it("uses the local Podman CLI for Podman container IDs", () => {
  const podmanId = "b".repeat(64);
  expect(shellCommand({ podmanId })).toEqual(["podman", "--remote=false", "exec", "-it", "--", podmanId, "sh"]);
});
