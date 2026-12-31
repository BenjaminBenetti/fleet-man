package desktop

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Probe describes one instance at the time of the check. No persistent cache:
// packages can be installed by hand, and a rebuild can replace the whole OS.
type Probe struct {
	Distribution string
	Environments []Environment
	// UseRoot requests the backend's root execution class for the package
	// transaction only. Probing and running the desktop always use the user.
	UseRoot bool

	distro distribution
}

type distribution struct {
	id, version, family, manager string
	major, minor                 int
	gnome                        string
}

// ProbeScript runs as the session user. Read os-release as data, including on
// images with a custom /etc/os-release. No package downloads or repository
// queries just to open the dialog.
func ProbeScript() string {
	commands := []string{"apt-get", "dnf", "microdnf", "apk", "pacman", "zypper"}
	for _, e := range catalog {
		profiles := e.commands(gnomeDevkit)
		if e.id == "gnome" {
			profiles = append(profiles, e.commands(gnomeGJS)...)
		}
		for _, profile := range profiles {
			commands = append(commands, strings.Fields(strings.ReplaceAll(profile, "|", " "))...)
		}
	}
	slices.Sort(commands)
	return fmt.Sprintf(`
printf 'FLEET_DESKTOP_PROBE\n'
for file in /etc/os-release /usr/lib/os-release; do
    [ -r "$file" ] || continue
    while IFS='=' read -r key value; do
        case "$key" in ID|VERSION_ID|ID_LIKE|PRETTY_NAME) printf '%%s=%%s\n' "$key" "$value";; esac
    done < "$file"
    break
done
if [ "$(id -u)" = 0 ]; then echo USER=root
elif command -v sudo >/dev/null 2>&1 && sudo -n true </dev/null >/dev/null 2>&1; then echo USER=sudo
elif command -v doas >/dev/null 2>&1 && doas -n true </dev/null >/dev/null 2>&1; then echo USER=doas
else echo USER=user
fi
for device in /dev/dri/renderD*; do
    [ -c "$device" ] || continue
    if [ -r "$device" ] && [ -w "$device" ]; then echo RENDER=yes; break; fi
    echo RENDER=denied
done
for cmd in %s; do
    command -v "$cmd" >/dev/null 2>&1 && echo "HAVE=$cmd"
done
for server in Xtigervnc Xvnc; do
    command -v "$server" >/dev/null 2>&1 || continue
    case "$("$server" -help 2>&1)" in
        *-rendernode*) echo VNC_RENDER=yes;;
    esac
    break
done
if command -v gnome-shell >/dev/null 2>&1 && options=$(gnome-shell --help 2>&1); then
    case "$options" in
        *--x11*) echo GNOME=x11;;
        *)
            case "$(LC_ALL=C gnome-shell --version 2>/dev/null)" in
                *" 49."*) echo GNOME=49;;
                *) echo GNOME=devkit;;
            esac;;
    esac
fi
exit 0
`, strings.Join(slices.Compact(commands), " "))
}

// ParseProbe accepts only known metadata fields. No part of a probe response
// (including distribution text) is interpolated into an installer.
func ParseProbe(output string, rootCapable bool) (Probe, error) {
	var p Probe
	var user, like, render string
	var started, vncRender bool
	have := make(map[string]bool)
	for raw := range strings.SplitSeq(output, "\n") {
		line := strings.TrimSpace(raw)
		if !started {
			started = line == "FLEET_DESKTOP_PROBE"
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.Trim(value, `"'`)
		switch key {
		case "ID":
			p.distro.id = strings.ToLower(value)
		case "ID_LIKE":
			like = strings.ToLower(value)
		case "VERSION_ID":
			p.distro.version = value
			major, rest, _ := strings.Cut(value, ".")
			minor, _, _ := strings.Cut(rest, ".")
			p.distro.major, _ = strconv.Atoi(major)
			p.distro.minor, _ = strconv.Atoi(minor)
		case "PRETTY_NAME":
			p.Distribution = value
		case "USER":
			user = value
		case "RENDER":
			render = value
		case "VNC_RENDER":
			vncRender = value == "yes"
		case "GNOME":
			p.distro.gnome = value
		case "HAVE":
			for _, cmd := range strings.Fields(value) {
				have[cmd] = true
			}
		}
	}
	if !started || !slices.Contains([]string{"root", "sudo", "doas", "user"}, user) {
		return Probe{}, errors.New("could not detect desktop support in this instance")
	}
	p.UseRoot = rootCapable && user == "user"
	if p.Distribution == "" {
		p.Distribution = p.distro.id + " " + p.distro.version
	}
	p.Distribution = distroLabel(p.Distribution)
	d := &p.distro
	d.family = systemFamily(d.id, like)
	d.manager = d.packageManager(have)
	mode := d.gnomeMode()
	for _, spec := range catalog {
		e := Environment{ID: spec.id, Name: spec.name}
		for _, commands := range spec.commands(mode) {
			if hasCommands(have, commands) {
				e.Installed = true
				break
			}
		}
		// On images without a Plasma X11 session, run a nested compositor.
		// An existing Plasma X11 install can always use software rendering.
		gpuKDE := spec.id == "kde" && !d.alpineSoftwarePlasma() && !(have["startplasma-x11"] && have["kwin_x11"]) &&
			(e.Installed || d.waylandPlasma())
		needsGPU := spec.id == "hyprland" || gpuKDE
		switch {
		case !e.Installed && d.family == "":
			e.UnavailableReason = "No desktop installer for " + p.Distribution + ". Use an image with the desktop and TigerVNC preinstalled."
		case !e.Installed && d.packages(spec.id) == "":
			e.UnavailableReason = e.Name + " is unavailable in the supported repositories for " + p.Distribution + ". Use an image with the desktop and its dependencies preinstalled."
		case spec.id == "hyprland" && user == "root":
			e.UnavailableReason = "Hyprland requires a non-root session user"
		case needsGPU && !vncRender && (d.family == "alpine" || d.id == "opensuse-tumbleweed"):
			e.UnavailableReason = "The TigerVNC build in " + p.Distribution + " lacks DRI3. Use an image with a TigerVNC server supporting -rendernode."
		case needsGPU && render != "yes":
			if render == "denied" {
				e.UnavailableReason = "The session user needs read and write access to a GPU render device (/dev/dri/renderD*)"
			} else {
				e.MissingAccelerator = true
				e.UnavailableReason = "This desktop needs a GPU accelerator with a render device (/dev/dri/renderD*)"
			}
		case e.Installed:
			// A working preinstallation needs no installer or elevated access.
		case d.manager == "":
			e.UnavailableReason = "The package manager for " + p.Distribution + " is unavailable"
		case user == "user" && !p.UseRoot:
			e.UnavailableReason = "Installing " + e.Name + " needs root, passwordless sudo or doas. Use an image with the desktop and TigerVNC preinstalled."
		}
		p.Environments = append(p.Environments, e)
	}
	return p, nil
}

// /etc/os-release is supplied by the image. Its label also appears in TUIs.
func distroLabel(value string) string {
	var b strings.Builder
	n := 0
	for _, r := range value {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			n++
			if n == 160 {
				break
			}
		}
	}
	if label := strings.TrimSpace(b.String()); label != "" {
		return label
	}
	return "this image"
}

// Match the exact distribution before its relatives. CentOS and RHEL clones
// include both rhel and fedora in ID_LIKE.
func systemFamily(id, like string) string {
	for _, name := range append([]string{id}, strings.Fields(like)...) {
		switch name {
		case "debian", "ubuntu":
			return "debian"
		case "rhel", "centos", "rocky", "almalinux", "ol":
			return "rhel"
		case "fedora", "arch", "alpine":
			return name
		case "suse", "opensuse", "opensuse-tumbleweed", "opensuse-leap", "sles":
			return "suse"
		}
	}
	return ""
}

func (d distribution) packageManager(have map[string]bool) string {
	choices := map[string][]string{
		"debian": {"apt-get"},
		"fedora": {"dnf", "microdnf"},
		"rhel":   {"dnf", "microdnf"},
		"arch":   {"pacman"},
		"alpine": {"apk"},
		"suse":   {"zypper"},
	}
	for _, manager := range choices[d.family] {
		if have[manager] {
			return manager
		}
	}
	return ""
}
