# fleet-man

## Kubernetes (minikube)

The devcontainer ships minikube, kubectl, kubectx, kubens and k9s, but the
minikube cluster is **off by default** to save memory. Turn it on before using
any of them:

```bash
.devcontainer/minikube.sh on       # start/resume; returns once the node is Ready
.devcontainer/minikube.sh off      # stop and free its memory; state kept for a fast restart
.devcontainer/minikube.sh status
```

- Once on, `minikube` is the current kubectl context, so kubectl, kubectx, kubens
  and k9s target it with zero setup.
- While off, kubectl fails with `current-context is not set` or connection
  refused. That means "run `on`", not a misconfiguration.
- The first `on` in a fresh container downloads ~1 GB (about a minute); later
  starts take ~10s.
- `on` passes extra flags to `minikube start` (e.g. `--memory=8g --cpus=4`);
  `minikube delete` wipes the cluster.
- Turn it off when you no longer need it.

## GUI parity

The desktop GUI (`fleet gui`) does everything the TUI does, and must keep doing
so: a change to what the TUI can do (an action, key, dialog row or setting)
needs its counterpart in the GUI.

- The renderer is `gui/src`. Actions are in the context menus
  (`actions/menus.tsx`), the command palette (`commands.tsx`), the panels and
  the dialogs; fleet settings in `panels/fleet.tsx`, global ones in
  `panels/settings.tsx`.
- It calls `FleetService` RPCs by name. What needs the user's machine, or rules
  the daemon does not enforce, is a method in `internal/gui/bridge`.
- After a `.proto` change run `make gui-types`; a test fails while
  `gui/src/api/proto.gen.ts` is stale.
- Users' plugins import `gui/src/plugin/api.tsx` as `"fleet"`: never break its
  exports. A new one goes into the guide, `internal/admiralskill/PLUGINS.md`.
- Check with `make gui-check` and `go test ./internal/gui/...`. Building and
  running it is in DEVELOPMENT.md under "GUI".

## Integration tests

Never run `integration/run.sh` or `integration/tests/*.sh` directly here. This
devcontainer is a fleet instance, and the TUI tests bind, unbind and kill on the
tmux server hosting your own session. Run them in a throwaway QA container; the
recipe, and the one for Kubernetes tests (`FLEET_QA_START_MINIKUBE=1`), is in
DEVELOPMENT.md under "Integration tests" and "Dev loop".
