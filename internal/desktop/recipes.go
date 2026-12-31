package desktop

// Each list names only desktop components. Distribution-wide desktop groups
// can replace the display manager, install a login screen and pull in a full
// office suite. Install nothing from outside the image's configured repos.
const (
	xfcePackages     = "xfce4-session xfce4-panel xfwm4 xfdesktop xfce4-settings xfce4-appfinder xfce4-terminal"
	matePackages     = "mate-session-manager mate-panel marco mate-settings-daemon mate-control-center mate-terminal mate-backgrounds caja"
	lxqtPackages     = "lxqt-session lxqt-panel lxqt-config pcmanfm-qt openbox qterminal"
	cinnamonPackages = "cinnamon cinnamon-session cinnamon-settings-daemon nemo xterm"
	plasmaPackages   = "plasma-workspace plasma-desktop konsole dolphin"
	gnomeBase        = "gnome-shell gnome-settings-daemon gnome-backgrounds nautilus xterm"
	hyprlandPackages = "hyprland foot wofi xdotool wl-clipboard"
	archXwayland     = "xorg-xwayland xorg-xwininfo xorg-xev"
	xwayland         = "xwayland xwininfo xev"
)

// Prefer the actual shell. For fresh installs use the distribution's
// release to select the same viewer that the launcher will run. GNOME 49's
// devkit fixes the output at 1280x800, so that release uses a GJS viewer.
func (d distribution) gnomeMode() gnomeMode {
	switch d.gnome {
	case "x11":
		return gnomeX11
	case "49":
		return gnomeGJS
	case "devkit":
		return gnomeDevkit
	}
	switch {
	case d.family == "fedora" && d.major == 43,
		d.family == "alpine" && d.major == 3 && d.minor == 23,
		d.id == "ubuntu" && d.major == 25 && d.minor == 10:
		return gnomeGJS
	case d.family == "arch", d.id == "opensuse-tumbleweed",
		d.family == "fedora" && d.major >= 44,
		d.family == "alpine" && (d.major > 3 || d.major == 3 && d.minor >= 24),
		d.id == "ubuntu" && d.major >= 26,
		d.id == "debian" && d.major >= 14:
		return gnomeDevkit
	}
	return gnomeX11
}

// The display, PipeWire and GStreamer packages are split differently
// across distros. Only the GNOME 49 viewer uses GJS and GStreamer directly.
func (d distribution) gnomePackages() string {
	base := gnomeBase
	var display, viewer, gst string
	switch d.family {
	case "debian":
		base += " libglib2.0-bin"
		display = "xwayland pipewire-bin"
		viewer = "mutter-dev-bin"
		gst = "gir1.2-gtk-3.0 gir1.2-gst-plugins-base-1.0 gstreamer1.0-x gstreamer1.0-plugins-base gstreamer1.0-pipewire"
	case "fedora", "rhel":
		base += " glib2"
		display = "xorg-x11-server-Xwayland xwininfo xev pipewire libglvnd-gles"
		viewer = "mutter-devkit"
		gst = "gtk3 gstreamer1-plugins-base pipewire-gstreamer"
	case "arch":
		base += " glib2"
		display = archXwayland + " pipewire"
		viewer = "mutter-devkit"
		gst = "gtk3 gst-plugins-base gst-plugin-pipewire"
	case "alpine":
		// GNOME Shell imports the Gdm and Polkit typelibs. Alpine
		// splits them out. Installing gdm does not enable OpenRC.
		base += " glib gdm polkit-common"
		display = xwayland + " pipewire"
		viewer = "mutter"
		gst = "gtk+3.0 gst-plugins-base gst-plugin-pipewire"
	case "suse":
		base += " glib2-tools"
		display = xwayland + " gawk pipewire"
		viewer = "mutter"
		gst = "typelib-1_0-Gtk-3_0 typelib-1_0-GstVideo-1_0 gstreamer-plugins-base gstreamer-plugin-pipewire"
	}
	switch d.gnomeMode() {
	case gnomeX11:
		return base
	case gnomeGJS:
		viewer = "gjs " + gst
	}
	return base + " xdotool wl-clipboard wireplumber " + display + " " + viewer
}

// The current Plasma packages on these releases only provide a Wayland
// session. Existing images with working X11 packages can still use them.
func (d distribution) waylandPlasma() bool {
	return d.family == "arch" || d.family == "alpine" || d.id == "opensuse-tumbleweed" ||
		(d.family == "fedora" && d.major >= 44)
}

// KWin through 6.6 supports software rendering on Alpine's Xvnc, which
// lacks DRI3 support. Newer KWin builds require it on the X11 backend.
func (d distribution) alpineSoftwarePlasma() bool {
	return d.family == "alpine" && d.major == 3 && d.minor < 25
}

// packages selects the packages available from the distribution that supply
// one environment's startup commands and TigerVNC. Empty means Fleet has no
// installer for that combination. A preinstalled environment is still usable.
func (d distribution) packages(id string) string {
	base, env := "", ""
	switch id {
	case "gnome":
		env = d.gnomePackages()
	case "mate":
		env = matePackages
	case "lxqt":
		env = lxqtPackages
	case "cinnamon":
		env = cinnamonPackages
	}
	switch d.family {
	case "debian":
		// dbus-x11 depends on the right provider of dbus-run-session
		// (dbus on Ubuntu 22.04, dbus-daemon on newer releases).
		base = "tigervnc-standalone-server dbus-x11 x11-xkb-utils xkb-data x11-utils x11-xserver-utils xauth fonts-dejavu-core libgl1-mesa-dri libegl-mesa0 libglx-mesa0"
		switch id {
		case "xfce":
			env = "xfce4 xfce4-terminal desktop-base"
		case "kde":
			env = plasmaPackages + " kwin-x11 libglib2.0-bin systemsettings"
			if d.id == "ubuntu" && d.major >= 26 {
				env += " plasma-session-x11"
			}
		case "hyprland":
			if (d.id == "ubuntu" && d.major >= 25) || (d.id == "debian" && d.major >= 14) {
				env = hyprlandPackages + " kwin-wayland xwayland"
			}
		}
	case "fedora", "rhel":
		base = "dbus-daemon dbus-x11 xorg-x11-xauth xkeyboard-config dejavu-sans-fonts mesa-dri-drivers mesa-libEGL mesa-libGL"
		if d.family == "rhel" {
			// RHEL 10 removed TigerVNC. Never add repositories or try to
			// install packages from an older release.
			if d.major >= 10 {
				return ""
			}
			base += " tigervnc-server-minimal xorg-x11-utils xorg-x11-server-utils xkbcomp"
		} else {
			base += " xkbcomp xprop xdpyinfo xset xrdb xrandr"
			if d.major >= 44 {
				base += " tigervnc-x11-server"
			} else {
				base += " tigervnc-server-minimal"
			}
		}
		switch id {
		case "xfce":
			env = xfcePackages + " Thunar"
		case "lxqt":
			if d.family == "rhel" {
				return ""
			}
			if d.major >= 43 {
				env += " lxqt-x11-session"
			}
		case "kde":
			env = plasmaPackages + " kwin-x11 glib2 plasma-systemsettings"
			if d.family == "rhel" {
				env = "plasma-workspace plasma-desktop plasma-workspace-x11 kwin-x11 konsole5 dolphin glib2 plasma-systemsettings"
			} else if d.major >= 40 {
				// Some Plasma updates obsolete kwin-x11 and
				// plasma-workspace-x11 with the Wayland builds.
				env += " plasma-workspace-x11 kwin xorg-x11-server-Xwayland xwininfo xev xdotool libglvnd-gles wl-clipboard"
			}
		}
	case "arch", "alpine":
		x11 := xwayland
		if d.family == "arch" {
			base = "tigervnc dbus xorg-xkbcomp xkeyboard-config xorg-xprop xorg-xdpyinfo xorg-xauth xorg-xset xorg-xrdb xorg-xrandr ttf-dejavu mesa libglvnd"
			x11 = archXwayland
		} else {
			base = "tigervnc dbus dbus-x11 xkbcomp xkeyboard-config xprop xdpyinfo xauth xset xrdb xrandr font-dejavu mesa-dri-gallium mesa-gl mesa-egl mesa-gles"
		}
		switch id {
		case "xfce":
			env = xfcePackages + " thunar"
		case "kde":
			env = plasmaPackages + " kwin xdotool wl-clipboard systemsettings " + x11
		case "hyprland":
			env = hyprlandPackages + " kwin " + x11
		case "cinnamon":
			if d.family == "alpine" {
				return ""
			}
		}
	case "suse":
		base = "xorg-x11-Xvnc xkbcomp xkeyboard-config xprop xdpyinfo xauth xset xrdb xrandr dejavu-fonts Mesa-dri Mesa-libEGL1 Mesa-libGL1"
		if d.major == 15 {
			base += " dbus-1 dbus-1-x11"
		} else {
			base += " dbus-1-daemon dbus-1-tools"
		}
		switch id {
		case "xfce":
			env = xfcePackages + " thunar"
		case "kde":
			switch {
			case d.major == 15:
				env = "plasma5-workspace plasma5-desktop kwin5 konsole dolphin systemsettings5"
			case d.id == "opensuse-tumbleweed":
				env = "plasma6-workspace plasma6-desktop kwin6 konsole dolphin xwayland xwininfo xev xdotool gawk glib2-tools libglvnd wl-clipboard systemsettings6"
			default:
				env = "plasma6-workspace plasma6-desktop plasma6-session-x11 kwin6-x11 konsole dolphin systemsettings6"
			}
		case "hyprland":
			if d.id == "opensuse-tumbleweed" {
				env = hyprlandPackages + " kwin6 xwayland xwininfo xev gawk libglvnd"
			}
		case "cinnamon":
			// Tumbleweed ships Cinnamon without the ICal typelib it
			// requires. Never force installation with broken dependencies.
			if d.id == "opensuse-tumbleweed" {
				return ""
			}
		}
	}
	if base == "" || env == "" {
		return ""
	}
	// Clipboard tools ship with new installs. A working desktop should
	// still start without them on preprovisioned or offline instances.
	return base + " xclip " + env
}
