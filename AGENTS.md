# fleet-man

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
