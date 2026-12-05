# Fleet GUI plugin registries – screenshot walkthrough

**[PR #308](https://github.com/BenjaminBenetti/fleet-man/pull/308) · [`4dd600b2`](https://github.com/BenjaminBenetti/fleet-man/commit/4dd600b2e4e211d38f342c44fed1e341395c3bbf)** · Production Fleet GUI renderer, driven with local Git repositories and synthetic example plugins. Captured in headless Chromium with Fleet’s real registry bridge and a fixture daemon, not a packaged Electron window. Plugins are switched off for the walkthrough; the registry actions and status labels are real.

## Find and add registries

### 01 · Plugins toolbar

Import…, Registries…, and Create pane are the only top actions.

[![Plugins toolbar](screens/01-plugins-empty-three-actions.png)](screens/01-plugins-empty-three-actions.png)

### 02 · No registries yet

The empty overview explains where a Git repository publishes its plugins.

[![No registries yet](screens/02-registries-empty.png)](screens/02-registries-empty.png)

### 03 · Add a registry

Enter the Git address and, optionally, a branch. Adding it does not install anything.

[![Add a registry](screens/03-add-registry-dialog.png)](screens/03-add-registry-dialog.png)

### 04 · Address validation

An unsupported address stays in the dialog with an inline explanation.

[![Address validation](screens/04-add-registry-address-error.png)](screens/04-add-registry-address-error.png)

### 05 · Unsupported registry format

Fleet explains the format mismatch without adding the source.

[![Unsupported registry format](screens/05-add-registry-unsupported-format.png)](screens/05-add-registry-unsupported-format.png)

### 12 · Registry list

Each source shows its address, plugin count, installed count where applicable, and last fetch.

[![Registry list](screens/12-registries-list.png)](screens/12-registries-list.png)

### 26 · Open registries from the command palette

Search for Plugin Registries and press Enter on Settings: Plugin Registries to open the page.

[![Open registries from the command palette](screens/26-command-palette.png)](screens/26-command-palette.png)

## Browse and install

### 06 · Registry catalog

Source, tracked branch, commit, fetch time and trust are visible above the available, invalid, and incompatible entries.

[![Registry catalog](screens/06-catalog-team-a.png)](screens/06-catalog-team-a.png)

### 07 · Plugin details

Expanded rows identify the plugin folder, version, API, files and source revision.

[![Plugin details](screens/07-catalog-details.png)](screens/07-catalog-details.png)

### 08 · First-install trust prompt

The dialog names the registry and warns that its plugins run with the authority of the Fleet GUI.

[![First-install trust prompt](screens/08-trust-first-install.png)](screens/08-trust-first-install.png)

### 09 · Installed in this registry

Hello Pane is now marked Installed; other entries keep their own status.

[![Installed in this registry](screens/09-catalog-installed.png)](screens/09-catalog-installed.png)

### 10 · Same ID in a different registry

Team B cannot replace Hello Pane: its row identifies Team A as the installed source.

[![Same ID in a different registry](screens/10-catalog-same-id-other-registry.png)](screens/10-catalog-same-id-other-registry.png)

### 11 · A non-plugin entry

A file directly under the plugins directory is flagged as not a folder and cannot be installed.

[![A non-plugin entry](screens/11-catalog-empty.png)](screens/11-catalog-empty.png)

### 25 · A registry with no plugins

The source was fetched successfully, but it publishes no plugin folders.

[![A registry with no plugins](screens/25-catalog-empty.png)](screens/25-catalog-empty.png)

## Installed plugins and updates

### 13 · Installed origins

Registry installs link to their source and show their version and revision. My Notes is marked Local plugin instead.

[![Installed origins](screens/13-plugins-origins-up-to-date.png)](screens/13-plugins-origins-up-to-date.png)

### 14 · One-click update

The installed row offers 1.0.0 → 1.1.0 from Team A, with an Update button.

[![One-click update](screens/14-plugins-update-available.png)](screens/14-plugins-update-available.png)

### 15 · Update in the catalog

The owning registry also offers Update to 1.1.0 on the plugin row.

[![Update in the catalog](screens/15-catalog-update-control.png)](screens/15-catalog-update-control.png)

### 16 · After the update

Hello Pane shows the newly installed version and revision, and returns to Up to date.

[![After the update](screens/16-plugins-updated.png)](screens/16-plugins-updated.png)

### 17 · Local edits are protected

When index.tsx has changed, Fleet explains why it did not update and withholds the Update button.

[![Local edits are protected](screens/17-plugins-local-edit-guard.png)](screens/17-plugins-local-edit-guard.png)

## Offline registries and removal

### 18 · Failed refresh, cached catalog

The fixture source was taken offline. The error appears above the last successfully fetched catalog.

[![Failed refresh, cached catalog](screens/18-catalog-fetch-failed.png)](screens/18-catalog-fetch-failed.png)

### 19 · Updates could not be checked

Standup Timer says “Could not check for updates” rather than “Up to date” when its source is unavailable.

[![Updates could not be checked](screens/19-plugins-check-failed.png)](screens/19-plugins-check-failed.png)

### 20 · A failed fetch in the registry list

The error badge is attached to Team B; the other sources remain available.

[![A failed fetch in the registry list](screens/20-registries-list-fetch-error.png)](screens/20-registries-list-fetch-error.png)

### 21 · Remove a registry

The confirmation explains that installed plugins stay, but this source will no longer supply updates.

[![Remove a registry](screens/21-remove-registry-confirm.png)](screens/21-remove-registry-confirm.png)

### 22 · Installed origin after removal

Standup Timer stays installed and keeps its source label. The label is marked “removed” and Fleet no longer offers updates.

[![Installed origin after removal](screens/22-plugins-registry-removed.png)](screens/22-plugins-registry-removed.png)

## Other update and ownership states

### 23 · Other reasons Fleet will not update

The installed rows distinguish changed content without a version bump, an older published version, a plugin no longer offered, an incompatible API, and an invalid version.

[![Other reasons Fleet will not update](screens/23-plugins-edge-states.png)](screens/23-plugins-edge-states.png)

### 24 · Conflict with a local plugin

My Notes already exists as a local plugin. The registry catalog explains the conflict instead of offering to overwrite it.

[![Conflict with a local plugin](screens/24-catalog-edge-states.png)](screens/24-catalog-edge-states.png)
