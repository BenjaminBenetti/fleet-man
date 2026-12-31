# Desktop sessions

Expand a running Linux instance in Fleet and choose **New session**.
**Terminal** is selected by default and keeps the usual tmux templates.
Switch to **Desktop** with the toggle or Ctrl+T. Choose a desktop environment
and, optionally, a name. Leaving it blank gives you names like `kde-1` and
`kde-2`.

![GNOME and KDE Plasma side by side on cosmos, with two more Hyprland sessions on the same instance](desktops/overview.webp)

<details>
<summary>Where to find New session and the desktop picker</summary>

Right-click the instance and choose **New session**, or select it and
press **a**. You can also click **+ new session** below its sessions.

| Instance menu | New session |
| --- | --- |
| ![New session highlighted on the cosmos instance](desktops/instance-menu.png) | ![Terminal selected by default with the existing templates](desktops/new-terminal.png) ![Desktop selected with the seven environment choices expanded](desktops/desktop-picker.png) |

</details>

## First launch

Fleet checks the instance's distribution, available commands, installation
permissions and render devices. Opening the dialog doesn't install anything.

| First launch of KDE Plasma | A second Hyprland session |
| --- | --- |
| ![KDE Plasma needs packages. The button says Install and create.](desktops/kde-install.png) | ![Hyprland is installed. Fleet suggests hyprland-2 and offers Create.](desktops/installed.png) |

- **Create** starts an installed desktop.
- **Install and create** installs missing packages inside this instance and
  then starts the desktop as the workspace user. Large desktops can require
  several GiB of downloads and disk space. The installer uses the image's
  configured repositories.
- **Unavailable** shows why a particular desktop can't run here. Other
  choices remain usable. If the instance needs a GPU and Fleet can request
  one, **Fleet settings** takes you straight to the
  [accelerator controls](#attach-an-accelerator).

Keep **Open it** checked to open the viewer when the desktop is ready. You
can choose **Run in background** and follow progress in **Activity → Jobs**.
When several desktops need packages, Fleet serializes setup in that instance
and checks again before each install. Canceling during preparation lets a
package transaction already in progress finish safely. Once the desktop
starts launching, you can leave the dialog and return to it from Explorer.

<details>
<summary>Follow a first install in the background</summary>

![The dialog offers Run in background while the package manager works](desktops/kde-progress.png)

Here, Hyprland waited for KDE Plasma to finish installing on `cosmos`.
Xfce on `atlas` could install at the same time.

![Activity shows the completed jobs and each step of the Hyprland installation](desktops/jobs.png)

</details>

## Running more than one desktop

Each **New session** creates a separate display with its own window manager,
session bus, desktop settings and application processes. You can mix
environments and start several copies of the same one. Fleet sets no session
count limit. All the desktops share the instance's CPU, memory, disk and any
GPU, along with the user's permissions, home directory and workspace files.
A program that uses a single shared profile in your home directory may still
need its own profile option to open a second copy.

![Two Hyprland sessions on cosmos. One has Dolphin and a terminal tiled together, and the other has its launcher open.](desktops/two-hyprland.webp)

- Click a desktop in Explorer to return to it. Right-click for **Open to the
  right**, **Open in a window**, **Rename** and **Delete**. You can also drag
  a session into the workspace to split or stack it.
- Drag a panel divider, resize a window or choose **Full screen**. All seven
  environments adjust the guest display to match the available space. Fleet
  scales the picture while the desktop catches up and when the panel is
  smaller than the display minimum of 32 × 32.
- Click inside a desktop to send it keyboard and mouse input. **Ctrl+Alt+G**
  returns both to Fleet.

<details>
<summary>See a running GNOME session resize</summary>

The same GTK test app shows the resolution that GNOME reports. The note
was pasted from the computer running Fleet.

| Narrow panel | After dragging the divider |
| --- | --- |
| ![GNOME reports 690 × 716](desktops/resize-narrow.png) | ![The same GNOME desktop reports 1086 × 716](desktops/resize-wide.png) |

</details>

### Keyboard capture

On a Linux host, click inside the desktop, select **Capture keyboard and
system shortcuts** in the toolbar, or enter **Full screen**. Fleet asks
your computer to send shortcuts such as **Super** and **Alt+Tab** to that
desktop. If GNOME asks whether to allow inhibiting shortcuts, choose
**Allow** to send them to the guest. Your host may reserve some shortcuts.

Opening a tab or reconnecting gives the desktop typing focus. **Super**
stays on your computer until you capture the keyboard. To return control
to Fleet, press **Ctrl+Alt+G** or click the keyboard button again. You can
do this without leaving full screen.

<details>
<summary>See which GNOME overview opens when you press Super</summary>

| With the keyboard captured | After releasing with Ctrl+Alt+G |
| --- | --- |
| ![The guest overview opens inside Fleet](desktops/keyboard-captured.webp) | ![The host overview opens with Fleet as a window](desktops/keyboard-released.webp) |

</details>

### Copy and paste

Use **Ctrl+C**, **Ctrl+X** and **Ctrl+V** in the focused desktop. On macOS
you can also use **⌘C**, **⌘X** and **⌘V**. In a terminal, use **Ctrl+Shift+C**
and **Ctrl+Shift+V** so **Ctrl+C** can still interrupt a command.

Fleet transfers up to 256 KiB of plain text per request. A background
desktop can't overwrite your computer's clipboard. To transfer text copied
through an application's menus, click **Copy desktop clipboard text to this
computer**. **Send clipboard text to desktop** lets you paste from the
application's own menu.

New installations include clipboard tools. For preinstalled desktops, use
`xclip` on X11 and `wl-clipboard` on Wayland. The fallback on older VNC
servers can be limited to Latin-1 text.

### Mouse capture

Most apps need only a click inside the desktop. For a 3D application that
turns the camera as you move the mouse, click **Capture mouse** or press
**Ctrl+Alt+M**. Fleet sends movement even after the pointer would have
reached a screen edge. Capture works in a panel and in full screen.

![The mouse icon is active and the toolbar shows Esc to release the mouse](desktops/mouse-capture.png)

Press **Esc** to release the mouse. **Ctrl+Alt+G** releases the mouse and
keyboard while keeping the panel in full screen. Click inside the desktop
to resume ordinary input. Switching away releases held keys and buttons.

After updating Fleet, create a new desktop session to get the latest
display and input setup. You can leave the existing session running while
you move your work. Reopening a tab reconnects to the original display.

<details>
<summary>Explorer, command palette, tabs and separate windows</summary>

Right-click a session or press **Ctrl+Shift+P** and search for its name.

| Explorer | Command palette |
| --- | --- |
| ![The session menu offers Show, Open to the right, Open in a window, Close the view, Rename and Delete](desktops/session-menu.png) | ![Searching for hyprland-2 shows the same actions](desktops/palette.png) |

Right-click a tab to rearrange the workspace. In a separate window, click
**Back to the main window** to dock it again.

| Tab menu | Desktop toolbar |
| --- | --- |
| ![Move to a window in the tab menu](desktops/tab-menu.png) | ![Release keys, capture the mouse, send and receive clipboard text and enter full screen](desktops/toolbar.png) |

![GNOME in a separate Fleet window over the KDE Plasma workspace, with Back to the main window highlighted](desktops/popout.webp)

</details>

**Closing a tab or quitting Fleet leaves a running desktop intact.** A new
client or restarted daemon discovers it through the instance. **Delete**
ends that desktop and its applications. Logging out of the desktop, stopping
the instance, or rebuilding it also ends the affected sessions.

**Save important files to the workspace first.** Each session uses a
temporary profile for desktop settings, caches and application data
(`XDG_DATA_HOME`). Ending the session removes that profile, including any
Trash contents stored there. Installed packages remain in the instance.
A rebuild from a fresh image may need to install them again.

<details>
<summary>Rename or end a session</summary>

| Rename keeps the desktop running | Delete ends the session |
| --- | --- |
| ![Change a desktop name to Design](desktops/rename.png) | ![Delete warns that applications close and the temporary profile is removed](desktops/delete.png) |

</details>

## Environment choices

The dialog checks the actual image each time. A complete preinstallation
can work on an image that Fleet has no installer for. A first-time install
needs root, passwordless `sudo` or `doas`, or a backend with a dedicated root
execution path. Fleet also needs to stage its helper at `/usr/bin/fleet`.

| Environment | Requirements and behavior |
| --- | --- |
| Xfce, MATE, LXQt, Cinnamon | Run on a virtual X display. Xfce is a useful first choice on CPU-only instances. |
| KDE Plasma | Uses Plasma X11 where installed. Wayland-only packages on Fedora 44, Arch and openSUSE Tumbleweed need a GPU render node. Alpine 3.23 and 3.24 can use software rendering. |
| GNOME | Uses GNOME Shell on X11 where available and a resizable virtual Wayland monitor on newer releases. A login manager and some system services may be absent. Screen locking can be unavailable. |
| Hyprland | Needs a non-root user and a GPU render node. Fleet starts a terminal and sets up a launcher for the session. |

<details>
<summary>See all seven environments running in Fleet</summary>

These are the application menus and launchers on two Arch Linux instances.
Your image determines the versions, appearance and apps that are available.

| Xfce | KDE Plasma |
| --- | --- |
| ![Xfce Applications menu](desktops/xfce.webp) | ![Plasma application launcher](desktops/kde.webp) |
| **GNOME** | **Hyprland** |
| ![GNOME Activities overview](desktops/gnome.webp) | ![Hyprland with the application launcher over a terminal](desktops/hyprland.webp) |
| **MATE** | **LXQt** |
| ![MATE Applications menu](desktops/mate.webp) | ![LXQt menu](desktops/lxqt.webp) |

**Cinnamon**

![Cinnamon menu](desktops/cinnamon.webp)

</details>

For desktops that require a GPU, the instance also needs a TigerVNC build
with DRI3 support. Fleet checks for the `-rendernode` option on Alpine and
openSUSE Tumbleweed, where the stock build can lack this feature.

For Hyprland, use **Alt+Enter** or **Super+Enter** for a terminal, **Alt+F2**
or **Super+R** for the application launcher, **Alt+F4** or **Super+Q** to
close a window, and **Super+1** through **Super+9** for workspaces.

Fleet has installation recipes for Debian and Ubuntu, Fedora and related
RPM distributions, Arch Linux, Alpine and openSUSE. Package availability
depends on the release. For example, stock Debian 13 and Fedora 44 lack
Hyprland in their default repositories. Arch provides all seven choices.
Some RHEL 9 derivatives need EPEL and CRB configured in the image. RHEL 10
requires a preinstalled desktop and display server. Fleet doesn't add
third-party repositories.

## Attach an accelerator

1. Open the fleet's **Settings → Instances** and turn on **Attach an
   accelerator**. The default is off.
2. Leave **Auto** selected or choose a particular Docker device. Refresh
   the list after changing hardware.
3. Create an instance, or save your work and **Rebuild** an existing one.
   Saving the setting never starts a rebuild. Turning off the setting also
   takes effect at the next create or rebuild.

![The accelerator picker offers Auto, AMD Radeon RX 9070 XT with 16 GiB and AMD Radeon 610M with 2 GiB](desktops/accelerator.png)

Fleet shows the GPU model and memory size when the Docker host reports
enough information. If two choices would look identical, Fleet adds the
Linux device name (for example, `renderD128`) to each. The setting still
uses the device ID, so an existing selection keeps working after an update.

<details>
<summary>Find the setting and apply it to an existing instance</summary>

| Start from the fleet menu | Or follow the shortcut from New session |
| --- | --- |
| ![Fleet settings in the studio fleet menu](desktops/fleet-menu.png) | ![Hyprland is unavailable without a render device and offers a Fleet settings button](desktops/no-device.png) |

Right-click the instance and choose **Rebuild** when you are ready to end
its running sessions.

![Rebuild warns that all desktop sessions on this instance will end](desktops/rebuild.png)

</details>

The setting applies to the whole instance. Use it only with trusted
workloads. GPU access lets processes in the instance use a host device.
A project's own GPU requests take precedence. A devcontainer clone inherits
its source's device configuration.

| Backend | What Fleet requests |
| --- | --- |
| Local Linux Docker | One verified DRM render node, with read/write access and its supplementary group if needed. For example, selecting `renderD128` maps only `/dev/dri/renderD128`. Fleet does not request privileged mode, a primary display device or host input devices. Compose applies the override to the workspace service. |
| Docker with the NVIDIA runtime | One GPU through Docker's GPU request. This is also available on remote Docker engines that advertise the runtime. Fleet preserves explicit NVIDIA driver capabilities from the project. |
| Kubernetes | **Auto** requests one GPU resource advertised by an eligible node with a supported NVIDIA, AMD or Intel device plugin. The cluster view shows detected resources. Availability and quotas still determine scheduling. A specific Docker device selection doesn't request a Kubernetes GPU. |
| Codespaces and Coder | The provider's machine or template supplies the hardware. |

If Fleet finds no suitable device, creation can proceed with a warning.
Desktops that support software rendering remain available. Access to a GPU
alone doesn't guarantee application acceleration. Drivers, the container's
graphics libraries, and the display server must support the device. In
particular, a compute GPU may lack the DRM render node that Hyprland needs.
Check `ls -l /dev/dri` in the instance and run `glxinfo -B` inside the
desktop if the image includes Mesa utilities.

## Terminal interface and connections

In the TUI, press **a** on an instance, **Ctrl+T** to switch to Desktop,
**Tab** or **Shift+Tab** to cycle environments, and **Enter** to create one.
Select a running desktop and press **Enter** to open it in Fleet GUI,
**r** to rename, or **d** to delete. A headless TUI prints the command to
run on a graphical client connected to the same daemon. The command includes
the session's unique ID, as in this example.

```sh
fleet gui --desktop studio/bravo/fb61bc77785abcff215363ffcbf43c33
```

In **Edit fleet**, use **Space** to toggle the accelerator, the left and
right arrows to change devices, and **r** to refresh.

<details>
<summary>Desktop controls in the TUI</summary>

| New session | Edit fleet |
| --- | --- |
| ![KDE Plasma selected for a new session called design](desktops/tui-new.png) | ![Radeon RX 9070 XT selected, with the full model and 16 GiB shown below](desktops/tui-accelerator.png) |

![The TUI lists all eight running sessions with hyprland-2 selected](desktops/tui-sessions.png)

</details>

Fleet carries the display through its existing daemon connection. TigerVNC
listens on a private socket inside the instance. No VNC port needs to be
published or forwarded. Use your normal authenticated connection for a remote
daemon. Keep your local screen locked when away, since Fleet configures
temporary desktop profiles to avoid unattended lockouts on passwordless images.
The GUI bundles the noVNC viewer with its source and notices in
`third-party/noVNC` inside the installed app.
