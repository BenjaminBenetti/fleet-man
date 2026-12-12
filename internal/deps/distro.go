package deps

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
)

// Family is a group of systems that install a tool with the same package
// manager and the same package names: Linux distributions, or macOS.
type Family string

const (
	FamilyDebian Family = "debian" // apt: Debian, Ubuntu, Mint, Pop!_OS, …
	FamilyFedora Family = "fedora" // dnf: Fedora and its spins
	FamilyRHEL   Family = "rhel"   // dnf: RHEL, CentOS Stream, Rocky, Alma, Oracle
	FamilyArch   Family = "arch"   // pacman: Arch, Manjaro, EndeavourOS, …
	FamilySUSE   Family = "suse"   // zypper: openSUSE, SLES
	FamilyMac    Family = "macos"  // Homebrew: macOS on Apple Silicon
	FamilyNone   Family = ""
)

// System is what this machine runs: the Linux distribution, from
// /etc/os-release, or macOS.
type System struct {
	ID     string   // ID, e.g. "ubuntu"
	Like   []string // ID_LIKE
	Name   string   // PRETTY_NAME, e.g. "Ubuntu 24.04.3 LTS"
	Family Family   // empty when fleet doesn't install with this one's packages

	// On macOS:
	Brew   string // brew's path; empty without Homebrew
	Engine App    // the app that runs Docker's daemon, if there is one
}

// packageManager is the binary each Linux family installs with.
var packageManager = map[Family]string{
	FamilyDebian: "apt-get",
	FamilyFedora: "dnf",
	FamilyRHEL:   "dnf",
	FamilyArch:   "pacman",
	FamilySUSE:   "zypper",
}

// osReleasePath and lookPath are seams for tests.
var (
	osReleasePath = "/etc/os-release"
	lookPath      = exec.LookPath
)

// DetectSystem describes the machine this runs on.
func DetectSystem() System {
	if runtime.GOOS == "darwin" {
		return detectMac(runtime.GOARCH)
	}
	return detectLinux()
}

// detectLinux reads /etc/os-release. Family is set only when the family's
// package manager is on the PATH as well.
func detectLinux() System {
	f, err := os.Open(osReleasePath)
	if err != nil {
		return System{}
	}
	defer f.Close()
	sys := parseOSRelease(f)
	if pm, ok := packageManager[sys.Family]; !ok || !found(pm) {
		sys.Family = FamilyNone
	}
	return sys
}

func found(binary string) bool {
	_, err := lookPath(binary)
	return err == nil
}

func parseOSRelease(r io.Reader) System {
	var sys System
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), "=")
		if !ok {
			continue
		}
		value = strings.Trim(value, `"'`)
		switch key {
		case "ID":
			sys.ID = value
		case "ID_LIKE":
			sys.Like = strings.Fields(value)
		case "PRETTY_NAME":
			sys.Name = value
		}
	}
	sys.Family = familyOf(sys.ID, sys.Like)
	return sys
}

// familyOf goes by ID, then by ID_LIKE. RHEL's clones name fedora in ID_LIKE
// too, so rhel is decided before fedora.
func familyOf(id string, like []string) Family {
	is := func(names ...string) bool {
		return slices.Contains(names, id) || slices.ContainsFunc(like, func(l string) bool { return slices.Contains(names, l) })
	}
	switch {
	case is("debian", "ubuntu"):
		return FamilyDebian
	case is("rhel", "centos", "rocky", "almalinux", "ol"):
		return FamilyRHEL
	case is("fedora"):
		return FamilyFedora
	case is("arch"):
		return FamilyArch
	case is("suse", "opensuse", "opensuse-tumbleweed", "opensuse-leap", "sles"):
		return FamilySUSE
	}
	return FamilyNone
}

// wlClipboardInstallURL returns the install reference URL for the
// wl-clipboard package, preferring the native distro package page when
// the distro is recognised.
func wlClipboardInstallURL() string {
	switch familyFromOSRelease() {
	case FamilyDebian:
		return "https://launchpad.net/ubuntu/+source/wl-clipboard"
	case FamilyFedora:
		return "https://packages.fedoraproject.org/pkgs/wl-clipboard/wl-clipboard/"
	}
	return "https://github.com/bugaevc/wl-clipboard"
}

func familyFromOSRelease() Family {
	f, err := os.Open(osReleasePath)
	if err != nil {
		return FamilyNone
	}
	defer f.Close()
	return parseOSRelease(f).Family
}
