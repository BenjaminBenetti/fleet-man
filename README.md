# Plugin registries: screenshot walkthrough

**Feature revision:** [`2faa2b18`](https://github.com/BenjaminBenetti/fleet-man/commit/2faa2b185745b2e75d96f4194298a29247b350f3) · [PR #308](https://github.com/BenjaminBenetti/fleet-man/pull/308)

Captured in Chromium, not the Electron shell. The production Fleet GUI uses its real registry bridge with local example Git repositories and a test daemon. The example plugins are switched off.

Jump to: [Search, restore and update](#search-restore-and-update) · [Registry setup](#registry-setup) · [Catalog and installation](#catalog-and-installation) · [Installed plugins and local changes](#installed-plugins-and-local-changes) · [Unavailable updates and registry removal](#unavailable-updates-and-registry-removal)

## Search, restore and update

### 01 · Search inside Team A Plugins

Typing “deploy” narrows this registry’s five plugins to Deploy Board.

[![Search inside Team A Plugins](screens/07-search-match.png)](screens/07-search-match.png)

### 02 · Local edits block Update

Hello Pane stays on 1.1.0. Its row names the changed file and offers Discard local changes.

[![Local edits block Update](screens/18-plugins-local-changes.png)](screens/18-plugins-local-changes.png)

### 03 · Confirm what gets replaced

The dialog names Team A and version 1.1.0. Plugin data stays; discarding edits does not install 1.2.0.

[![Confirm what gets replaced](screens/20-discard-dialog.png)](screens/20-discard-dialog.png)

### 04 · Restored, not updated

Hello Pane is back on 1.1.0 and still off. Update to 1.2.0 is now enabled.

[![Restored, not updated](screens/22-after-discard.png)](screens/22-after-discard.png)

### 05 · Apply the update separately

After clicking Update, Hello Pane shows 1.2.0 from Team A and is up to date.

[![Apply the update separately](screens/23-updated-after-discard.png)](screens/23-updated-after-discard.png)

## Registry setup

### 06 · No registries yet

Add a registry by Git address, or return to installed plugins.

[![No registries yet](screens/02-registries-empty.png)](screens/02-registries-empty.png)

### 07 · Add a registry

Enter its Git address. Leave Branch blank to use the default.

[![Add a registry](screens/03-add-registry.png)](screens/03-add-registry.png)

### 08 · Address needs a scheme

A bare local path gets an inline hint with accepted address formats.

[![Address needs a scheme](screens/04-add-registry-address-error.png)](screens/04-add-registry-address-error.png)

### 09 · Saved registries

The list shows each source and how many of its plugins are installed.

[![Saved registries](screens/14-registries-list.png)](screens/14-registries-list.png)

## Catalog and installation

### 10 · Before filtering

Team A’s catalog shows its source, five plugins and the search field above the list.

[![Before filtering](screens/06-catalog.png)](screens/06-catalog.png)

### 11 · No matches

“zzz” matches none of the five plugins. Clear search removes the filter.

[![No matches](screens/08-search-no-match.png)](screens/08-search-no-match.png)

### 12 · A genuinely empty registry

With no published plugins, the catalog says “No plugins yet” and has no search box.

[![A genuinely empty registry](screens/13-catalog-empty.png)](screens/13-catalog-empty.png)

### 13 · Search in a narrow window

In a 1,000-pixel window, “notes” finds Release Notes and leaves its Install button accessible.

[![Search in a narrow window](screens/34-search-narrow.png)](screens/34-search-narrow.png)

### 14 · Plugin details

Expanded rows show the folder, plugin API, file count and revision.

[![Plugin details](screens/09-catalog-details.png)](screens/09-catalog-details.png)

### 15 · Trust before first install

The prompt names the source and warns that plugins have the app’s access to files, fleets and the network.

[![Trust before first install](screens/10-trust-first-install.png)](screens/10-trust-first-install.png)

### 16 · Same ID in another registry

Team B also lists Hello Pane. Its row identifies Team A as the installed source.

[![Same ID in another registry](screens/12-catalog-same-id.png)](screens/12-catalog-same-id.png)

## Installed plugins and local changes

### 17 · Update from the installed row

Hello Pane’s row offers Team A’s 1.1.0. My Notes is labeled as a local plugin.

[![Update from the installed row](screens/16-plugins-update-row.png)](screens/16-plugins-update-row.png)

### 18 · Edited in the catalog

The catalog shows 1.2.0, marks the installed 1.1.0 as edited and offers Discard instead of Update.

[![Edited in the catalog](screens/19-catalog-edited.png)](screens/19-catalog-edited.png)

### 19 · A later edit stops Discard

Another edit after the dialog opened makes the confirmation stale. Fleet refuses to discard.

[![A later edit stops Discard](screens/21-discard-stale-refused.png)](screens/21-discard-stale-refused.png)

### 20 · An added file stops Update

Update detects an added hidden file. The same row now offers Discard local changes.

[![An added file stops Update](screens/24-update-refused-hidden-file.png)](screens/24-update-refused-hidden-file.png)

### 21 · Recovery when the manifest is missing

The unloaded plugin still has its Team A origin and a Discard action, even though it is no longer listed there.

[![Recovery when the manifest is missing](screens/26-unlisted-row-missing-manifest.png)](screens/26-unlisted-row-missing-manifest.png)

### 22 · Restored from the installed revision

Hello Pane is recognized again at 1.2.0 and stays off. The registry still does not list it.

[![Restored from the installed revision](screens/27-unlisted-restored.png)](screens/27-unlisted-restored.png)

## Unavailable updates and registry removal

### 23 · Failed refresh keeps the catalog

Team B’s registry is unavailable. Its last fetched list stays visible with a warning.

[![Failed refresh keeps the catalog](screens/29-catalog-fetch-failed.png)](screens/29-catalog-fetch-failed.png)

### 24 · Failed update check

Standup Timer shows “Could not check for updates,” not “Up to date.”

[![Failed update check](screens/30-plugins-check-failed.png)](screens/30-plugins-check-failed.png)

### 25 · Remove a registry

The confirmation explains that installed plugins stay but stop receiving updates from this source.

[![Remove a registry](screens/31-remove-registry.png)](screens/31-remove-registry.png)

### 26 · Why an update is unavailable

Installed rows distinguish older, missing, incompatible and invalid registry versions from eligible updates.

[![Why an update is unavailable](screens/33-plugins-edge-states.png)](screens/33-plugins-edge-states.png)

Archive: [earlier screenshots at `4dd600b2`](https://github.com/BenjaminBenetti/fleet-man/blob/cec4ebfe3e3114346cc53a6803da55a030096544/README.md); these predate this revision.
