package desktop

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func probeFor(t *testing.T, fields string, rootCapable bool) Probe {
	t.Helper()
	p, err := ParseProbe("shell greeting\r\nFLEET_DESKTOP_PROBE\r\n"+fields, rootCapable)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Environments) != len(catalog) {
		t.Fatalf("probe gave %d environments, want %d", len(p.Environments), len(catalog))
	}
	return p
}

func optionFor(t *testing.T, p Probe, id string) Environment {
	t.Helper()
	for _, e := range p.Environments {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("no environment %q", id)
	return Environment{}
}

func TestDesktopRecipes(t *testing.T) {
	// Release-specific splits matter. Examples include Fedora's Xvnc
	// package change, Ubuntu's Plasma X11 launcher and Mutter's devkit.
	for _, tt := range []struct {
		id, like, version, manager, env, packages string
	}{
		{"debian", "", "13", "apt-get", "xfce", "xfce4 tigervnc-standalone-server libgl1-mesa-dri"},
		{"linuxmint", "ubuntu debian", "22", "apt-get", "cinnamon", "cinnamon-session dbus-x11"},
		{"ubuntu", "debian", "26.04", "apt-get", "kde", "plasma-session-x11 kwin-x11 systemsettings"},
		{"ubuntu", "debian", "25.10", "apt-get", "gnome", "gjs gir1.2-gtk-3.0 gir1.2-gst-plugins-base-1.0 gstreamer1.0-pipewire gstreamer1.0-x"},
		{"ubuntu", "debian", "26.04", "apt-get", "gnome", "mutter-dev-bin pipewire-bin wl-clipboard"},
		{"fedora", "", "44", "dnf", "gnome", "tigervnc-x11-server mutter-devkit xev libglvnd-gles"},
		{"fedora", "", "44", "dnf", "kde", "kwin xorg-x11-server-Xwayland xdotool wl-clipboard"},
		{"fedora", "", "43", "dnf", "gnome", "gjs gstreamer1-plugins-base pipewire-gstreamer wireplumber"},
		{"fedora", "", "44", "dnf", "lxqt", "lxqt-x11-session openbox"},
		{"fedora", "", "42", "dnf", "xfce", "tigervnc-server-minimal xfce4-session"},
		{"rocky", "rhel centos fedora", "9.4", "microdnf", "mate", "mate-session-manager xorg-x11-utils"},
		{"arch", "", "", "pacman", "hyprland", "hyprland kwin xorg-xwayland xorg-xev mesa wl-clipboard"},
		{"alpine", "", "3.23", "apk", "kde", "kwin xwayland mesa-dri-gallium"},
		{"alpine", "", "3.23", "apk", "gnome", "gdm polkit-common pipewire gjs gst-plugins-base gst-plugin-pipewire"},
		{"opensuse-tumbleweed", "opensuse suse", "20261001", "zypper", "xfce", "xfce4-session"},
		{"opensuse-leap", "suse", "15.6", "zypper", "kde", "dbus-1 plasma5-workspace kwin5"},
		{"opensuse-leap", "suse", "16.0", "zypper", "kde", "dbus-1-daemon plasma6-session-x11 kwin6-x11"},
	} {
		t.Run(tt.id+"-"+tt.env, func(t *testing.T) {
			fields := fmt.Sprintf("ID=%s\nID_LIKE=\"%s\"\nVERSION_ID='%s'\nHAVE=%s\nUSER=sudo\nRENDER=yes\n", tt.id, tt.like, tt.version, tt.manager)
			p := probeFor(t, fields, false)
			if p.distro.manager != tt.manager {
				t.Fatalf("chose %q for %s", p.distro.manager, p.Distribution)
			}
			s, err := InstallScript(tt.env, p)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(s, tt.manager+" ") {
				t.Fatalf("missing install command for %s", tt.manager)
			}
			for _, pkg := range strings.Fields(tt.packages) {
				if !strings.Contains(" "+p.distro.packages(tt.env)+" ", " "+pkg+" ") {
					t.Errorf("missing package %q", pkg)
				}
			}
			for _, e := range p.Environments {
				s, err := InstallScript(e.ID, p)
				if e.UnavailableReason != "" {
					if err == nil {
						t.Errorf("no error for unavailable %s", e.ID)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(" "+p.distro.packages(e.ID)+" ", " xclip ") {
					t.Errorf("missing X11 clipboard tool for %s on %s", e.ID, p.Distribution)
				}
				if out, err := exec.Command("sh", "-n", "-c", s).CombinedOutput(); err != nil {
					t.Fatalf("%s %s: %v: %s", tt.id, e.ID, err, out)
				}
			}
		})
	}
}

func TestDesktopExistingShellCapabilitiesOverrideDistro(t *testing.T) {
	const shell = "HAVE=Xvnc dbus-run-session xkbcomp xprop gnome-shell gdbus gsettings xterm\n"
	const viewer = "HAVE=/usr/libexec/mutter-devkit pipewire wireplumber"
	for _, tt := range []struct {
		fields string
		ready  bool
	}{
		{"ID=fedora\nVERSION_ID=44\nGNOME=x11", true},
		{"ID=debian\nVERSION_ID=13\nGNOME=devkit", false},
		{"ID=debian\nVERSION_ID=13\nGNOME=devkit\n" + viewer, false},
		{"ID=debian\nVERSION_ID=13\nGNOME=devkit\n" + viewer + " Xwayland xwininfo xev xdotool awk", true},
		{"ID=alpine\nVERSION_ID=3.23", false},
		{"ID=alpine\nVERSION_ID=3.23\n" + viewer + " Xwayland xwininfo xev xdotool awk", false},
		{"ID=fedora\nVERSION_ID=43\nHAVE=gjs pipewire wireplumber Xwayland xwininfo xev xdotool awk", true},
		{"ID=custom\nGNOME=49\nHAVE=gjs pipewire wireplumber Xwayland xwininfo xev xdotool awk", true},
		{"ID=alpine\nVERSION_ID=3.9", true},
	} {
		p := probeFor(t, "USER=user\n"+shell+tt.fields, false)
		if got := optionFor(t, p, "gnome").Installed; got != tt.ready {
			t.Errorf("GNOME readiness for %s: got %t", tt.fields, got)
		}
		// Existing sessions can use the VNC clipboard or install clipboard
		// tools separately. Missing them must never trigger provisioning.
		if tt.ready {
			if script, err := InstallScript("gnome", p); err != nil || script != ":" {
				t.Errorf("unexpected install for %s: %q, %v", tt.fields, script, err)
			}
		}
	}
}

func TestDesktopGNOMEInstallerMatchesLaunchMode(t *testing.T) {
	for _, tc := range []struct {
		version, shell string
		mode           gnomeMode
	}{
		{"24.04", "", gnomeX11},
		{"25.10", "", gnomeGJS},
		{"26.04", "", gnomeDevkit},
		{"26.04", "x11", gnomeX11},
		{"26.04", "49", gnomeGJS},
		{"24.04", "devkit", gnomeDevkit},
	} {
		p := probeFor(t, "ID=ubuntu\nUSER=sudo\nHAVE=apt-get\nVERSION_ID="+tc.version+"\nGNOME="+tc.shell, false)
		script, err := InstallScript("gnome", p)
		if err != nil {
			t.Fatal(err)
		}
		for tool, want := range map[string]bool{
			"xwayland": tc.mode != gnomeX11, "xdotool": tc.mode != gnomeX11,
			"wl-clipboard": tc.mode != gnomeX11, "pipewire-bin": tc.mode != gnomeX11,
			"wireplumber": tc.mode != gnomeX11, "gjs": tc.mode == gnomeGJS,
			"mutter-dev-bin": tc.mode == gnomeDevkit,
		} {
			if strings.Contains(script, tool) != want {
				t.Errorf("Ubuntu %s shell %q: expected %s present=%v", tc.version, tc.shell, tool, want)
			}
		}
	}
}

func TestDesktopPreinstalledNoPrivileges(t *testing.T) {
	for _, spec := range catalog {
		if !ValidEnvironment(spec.id) || EnvironmentName(spec.id) != spec.name {
			t.Errorf("invalid catalog entry %v", spec)
		}
		for _, commands := range spec.commands(gnomeX11) {
			for _, server := range []string{"Xvnc", "Xtigervnc"} {
				have := strings.Replace(commands, "Xtigervnc|Xvnc", server, 1)
				fields := "ID=custom\nUSER=user\nRENDER=yes\nHAVE=" + have
				p := probeFor(t, fields, false)
				if e := optionFor(t, p, spec.id); !e.Installed || e.UnavailableReason != "" {
					t.Fatalf("%s should run without root or package manager: %+v", spec.id, e)
				}
				if s, err := InstallScript(spec.id, p); s != ":" || err != nil {
					t.Errorf("unnecessary install for %s: %s, %v", spec.id, s, err)
				}
			}
		}
	}
}

func TestDesktopCapabilities(t *testing.T) {
	for _, tt := range []struct {
		fields, id, reason string
	}{
		{"ID=unknown\nHAVE=apt-get\nUSER=root", "xfce", "No desktop installer"},
		{"ID=ubuntu\nHAVE=dnf\nUSER=root", "mate", "package manager"},
		{"ID=debian\nHAVE=apt-get\nUSER=user", "mate", "needs root"},
		{"ID=debian\nHAVE=apt-get\nUSER=sudo\nVERSION_ID=13\nRENDER=yes", "hyprland", "repositories"},
		{"ID=rocky\nHAVE=dnf\nUSER=sudo\nVERSION_ID=10.1", "xfce", "repositories"},
		{"ID=fedora\nHAVE=dnf\nUSER=sudo\nVERSION_ID=44", "kde", "accelerator"},
		{"ID=fedora\nHAVE=dnf\nUSER=sudo\nVERSION_ID=44\nRENDER=yes", "kde", ""},
		{"ID=alpine\nHAVE=apk\nUSER=doas\nVERSION_ID=3.23", "kde", ""},
		{"ID=alpine\nHAVE=apk\nUSER=doas\nVERSION_ID=3.23\nRENDER=yes", "hyprland", "DRI3"},
		{"ID=alpine\nHAVE=apk\nUSER=doas\nVERSION_ID=3.25\nRENDER=yes", "kde", "DRI3"},
		{"ID=opensuse-tumbleweed\nHAVE=zypper\nUSER=sudo\nRENDER=yes", "kde", "DRI3"},
		{"ID=opensuse-tumbleweed\nHAVE=zypper Xvnc\nUSER=sudo\nRENDER=yes\nVNC_RENDER=yes", "kde", ""},
		{"ID=arch\nHAVE=pacman\nUSER=root\nRENDER=yes", "hyprland", "non-root"},
		{"ID=arch\nHAVE=pacman\nUSER=sudo", "hyprland", "accelerator"},
		{"ID=arch\nHAVE=pacman\nUSER=sudo\nRENDER=denied", "hyprland", "access"},
		{"ID=arch\nHAVE=pacman\nUSER=sudo\nRENDER=denied", "kde", "access"},
		{"ID=debDerivative\nID_LIKE='debian'\nHAVE=apt-get\nUSER=doas", "xfce", ""},
		{"ID=arch\nHAVE=pacman Xvnc dbus-run-session xkbcomp xprop startplasma-x11 kwin_x11 plasmashell\nUSER=user", "kde", ""},
	} {
		p := probeFor(t, tt.fields, false)
		e := optionFor(t, p, tt.id)
		if tt.reason == "" && e.UnavailableReason != "" || !strings.Contains(e.UnavailableReason, tt.reason) {
			t.Errorf("%q / %s: got %q, wanted %q", tt.fields, tt.id, e.UnavailableReason, tt.reason)
		}
	}
	p := probeFor(t, "ID=debian\nUSER=user\nHAVE=apt-get", true)
	if !p.UseRoot || optionFor(t, p, "xfce").UnavailableReason != "" {
		t.Error("a backend root class should be sufficient without sudo")
	}
}

func TestDesktopUntrustedProbe(t *testing.T) {
	for _, output := range []string{"", "USER=root", "FLEET_DESKTOP_PROBE\nUSER=bogus"} {
		if _, err := ParseProbe(output, true); err == nil {
			t.Errorf("invalid probe %q was accepted", output)
		}
	}
	for _, p := range []Probe{{}, {Environments: []Environment{{ID: "xfce"}}}} {
		if _, err := InstallScript("xfce", p); err == nil {
			t.Fatal("installer accepted incomplete probe")
		}
	}
	if p := probeFor(t, "USER=user", false); p.Distribution != "this image" {
		t.Errorf("missing os-release fallback: %q", p.Distribution)
	}
	const payload = "$(touch /tmp/injected)"
	p := probeFor(t, "ID="+payload+"\nID_LIKE=debian\nPRETTY_NAME=\"\x1b[34m"+payload+strings.Repeat("x", 500)+"\"\nUSER=root\nHAVE=apt-get", false)
	if strings.Contains(p.Distribution, "\x1b") || len(p.Distribution) > 160 {
		t.Errorf("unsafe distribution label %q", p.Distribution)
	}
	if s, err := InstallScript("xfce", p); err != nil || strings.Contains(s, payload) {
		t.Errorf("installation command includes untrusted metadata or failed: %v", err)
	}
	for _, id := range []string{"", "XFCE", "../gnome", "xfce; id", "kde\nxterm"} {
		if ValidEnvironment(id) || EnvironmentName(id) != id {
			t.Errorf("invalid desktop ID accepted: %q", id)
		}
		if _, err := InstallScript(id, p); err == nil {
			t.Errorf("generated installer for %q", id)
		}
	}
}
