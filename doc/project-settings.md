# Project-local Claude settings

Enable the fleet's Claude Code mount and rebuild existing instances to apply
it. Fleet runs its staged helper as the remote user in the configured
workspace on create, clone, rebuild and start. New project leaves are regular
0600 files. Fleet adds local Git excludes under `.git/info` if needed. A
repository can already exclude the file. Coder and Codespaces have no shared
mount support. Disabling the mount stops synchronization.

While fleetd runs, it checks eligible running instances ten seconds after
each pass, two instances at a time. Each check uses one bounded backend exec
and reads the current pathname. A change usually reaches a sibling within
two passes. A second exec applies or acknowledges changes. Each exec has a
15-second deadline. Slow or unreachable instances extend the interval.
Stop, rebuild and instance teardown attempt a final pass. At rebuild or
teardown a valid conflicting local document is also saved privately beside
the daemon revision in a content-addressed `.recovery` file. Stop/start, pod recovery
and daemon restart resume from disk. Wait for a sibling to observe a critical
edit before destroying the only checkout containing it.

The daemon stores private revisions in
`~/.fleet/project-settings/<fleet-project>/<scope>.json`. Docker and both
Kubernetes tiers reach the same store over Fleet's existing exec channel.
The key includes the persisted fleet name and source, the Git first-parent
root commit, the configured directory relative to the repository root, and
the bytes of each `.mcp.json` from there to the root. A server name alone
cannot establish a match. Clones and Git-backed templates with that identity
share settings. Other launch directories receive no file from this helper.
A change of scope in a managed checkout holds sync for review.

## Saves, resets and conflicts

Fleet accepts complete JSON objects up to 256 KiB and preserves their bytes,
including unknown fields. Zero-byte, malformed or oversized settings stay in
the checkout. Saving `{}` or removing a managed leaf resets the shared
document; Fleet materializes the reset as a regular `{}` file. A checkout
that missed the reset pulls it on its next pass. An independently edited
stale checkout keeps its own copy for review.

A private receipt at `.git/fleet-project-settings-<directory hash>.json`
records the scope, revision and content digest last seen in that checkout.
Fleet serializes updates at the daemon, compares both sides to that receipt,
and rechecks the checkout before installing anything. Concurrent edits to
different copies can require a human choice, even for disjoint keys. Fleet
reports the hold in the provisioning warning or in `fleet.log`. To reconcile,
back up both documents privately, bring the held checkout to the exact shared
contents, allow one pass to acknowledge them, then save the reviewed edit.
A current sibling provides the shared contents. On the daemon the revision's
`Data` field contains those bytes encoded in base64.

A fresh install uses a same-directory atomic rename. A pull exchanges the
staged file with the existing entry so a final racing save remains
recoverable. An interrupted or contested exchange can leave an ignored
`.claude/.fleet-settings-swap`; sync pauses while it exists. Inspect the
leaf and the swap as directory entries, back up both, and restore the intended
regular file before moving the swap away. Explicitly review any outstanding
conflict on the next pass.

## Upgrading older instances

Quiesce old writers, back up local overrides and the fleet's original
`files/claude-settings.local.json`, then upgrade Fleet and rebuild the
instances. An old binary continues to use its fleet-wide backing. New
instances do not write project edits back to it.

Fleet detaches only its exact untracked legacy link with a valid backing
under the mounted files directory. It retains that backing. Existing
regular files, including edits made after detaching a link by hand, can seed
a new project when the legacy backing is empty or the original `{}` seed.
A differing established revision holds the local file for reconciliation.

A populated legacy backing predates project and declaration fingerprints.
Fleet preserves its values in checkouts that used the link. Before importing
them into a new scope, review one checkout's local document and its current
declarations, including denials and unknown fields. Save any corrections
and allow a pass. In that checkout's Git directory, rename the matching
`fleet-project-settings-<directory hash>.json.pending` file to the same name
ending in `.json.reviewed`. The directory hash is SHA-256 of the configured
workspace's repository-relative path (a single dot at the root), with no
newline. The token selects those exact local bytes, legacy backing and scope.
One selection seeds that project. Fresh siblings can then pull normally.
Keep the old backing for recovery and any older clients.

Fleet holds tracked entries (including staged removal), foreign links,
linked Git directories, shallow or missing Git history, unreadable
declarations and read-only paths. Workspace filesystems must support Linux
atomic no-replace rename and exchange. Check the warning and keep the local
overrides when a layout cannot support sync. To rebind after an intentional
declaration or project change, back up the local file and its receipt, then
move both aside and rebuild. Reapply reviewed choices for the new scope.
