# Project-local Claude settings

Enable the fleet's Claude Code mount and every instance of a project shares
one `.claude/settings.local.json`: the permissions and MCP approvals Claude
Code saves there in one instance reach the others. Coder and Codespaces have
no shared mount support; disabling the mount stops synchronization.

## Where the file is

The file is a regular, 0600, Git-excluded file at the repository root, also
when the configured `workspaceFolder` is a subdirectory (Claude Code uses
the Git root for local settings since v2.1.211). Fleet adds the exclude
under `.git/info` when the repository does not already ignore it.

The project is the fleet's name and remote, the repository's first commit
and the configured workspace folder. Branches and `.mcp.json` changes do
not split it. A checkout whose project changes (a new workspace folder, or
rewritten history) brings its file into the new one.

## How it syncs

The helper is the instance's staged Fleet binary (`fleet project-settings`),
run as the remote user in the workspace. Fleet stages its own binary there
before the first sync of each instance, so instances made by an older Fleet
join without a rebuild.

Fleet syncs on create, clone, rebuild, start, stop and teardown. While fleetd
runs, it checks running instances ten seconds after each pass, two at a
time; an edit usually reaches the other instances within two passes. The
daemon keeps each project's settings in
`~/.fleet/project-settings/<project>/<scope>.json`, and the last 32
revisions beside it as merge bases.

- An edit made on the latest settings is taken as it is.
- Edits made in two instances at once merge three ways, from the revision
  both started from: what each changed survives, lists such as
  `permissions.allow` merge as sets, and a value both changed takes the
  later one's. Without that revision, what either has is kept.
- Saving `{}` or removing the file resets the settings everywhere, unless
  they changed meanwhile.
- A new instance takes the project's settings. One that already has its own
  file merges it in.
- A file that is not a complete JSON object of at most 256 KiB (a save under
  way, say) waits in its checkout until it is.

An install raced by a save is undone and retried on the next pass. Anything
it left in `.claude/.fleet-settings-swap` is kept in the Git directory as
`fleet-project-settings-swap-<digest>.json`.

## Upgrading from the shared file

Before project sync, every instance linked `.claude/settings.local.json` to
one file for the fleet, `files/claude-settings.local.json` in the shared
mount. Nothing needs doing by hand:

- The first new instance of a project starts its settings from that file.
- An old instance gets the current Fleet binary on its next sync; its link
  becomes a regular file, and what the shared file has merges into the
  project's settings.
- The shared file stays as it was, for any older Fleet still using it.

## Removing an instance

Rebuild and teardown sync the checkout one last time first. When that pass
cannot finish, removal still goes ahead: the result and `fleet.log` carry
`final project settings sync <fleet>/<instance>: ...`, and a valid local file
is kept beside the project's settings as `<scope>-<digest>.recovery`. A
pass that could not read the checkout (the helper unreachable, say) has
nothing to keep; look for the edit in another instance.

## What stops sync

Fleet leaves a checkout alone, and says why in the instance's warning and
`fleet.log`, when the file or `.claude` is tracked by Git or is a link
elsewhere, the checkout is not a full Git clone owned by the remote user
(a shallow clone, a linked worktree, a home directory, a separate mount on
the path), a path is read-only, or the filesystem lacks Linux atomic
rename and exchange.

A nested workspace that still has a launch-directory settings file, link or
receipt from an older Claude Code or Fleet waits for it to be moved aside,
since Claude could read both files: keep what you need in the root file.
