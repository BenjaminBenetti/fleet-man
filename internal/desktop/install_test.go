package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run the exact probe and installer in a PATH that cannot reach any real
// package manager. Use a real flock when testing concurrent installation.
type installBox struct {
	t   *testing.T
	dir string
	bin string
}

func newInstallBox(t *testing.T) *installBox {
	dir := t.TempDir()
	box := &installBox{t: t, dir: dir, bin: filepath.Join(dir, "bin")}
	if err := os.Mkdir(box.bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mkdir", "chmod", "sleep", "env"} {
		box.tool(name)
	}
	box.fake("id", "echo 0")
	return box
}

func (b *installBox) tool(name string) {
	b.t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		b.t.Skipf("requires %s", name)
	}
	if err := os.Symlink(path, filepath.Join(b.bin, name)); err != nil {
		b.t.Fatal(err)
	}
}

func (b *installBox) fake(name, body string) {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		b.t.Fatal(err)
	}
}

func (b *installBox) command(script string) *exec.Cmd {
	cmd := exec.CommandContext(b.t.Context(), "sh", "-c", script)
	cmd.Env = []string{"PATH=" + b.bin, "HOME=" + b.dir}
	cmd.Dir = b.dir
	return cmd
}

func (b *installBox) read(name string) string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.dir, name))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

func (b *installBox) probe() Probe {
	b.t.Helper()
	script := strings.Replace(ProbeScript(), "/etc/os-release /usr/lib/os-release", `"$HOME/release"`, 1)
	out, err := b.command(script).CombinedOutput()
	if err != nil {
		b.t.Fatalf("probe: %v: %s", err, out)
	}
	p, err := ParseProbe(string(out), false)
	if err != nil {
		b.t.Fatalf("parse: %v: %s", err, out)
	}
	return p
}

func installXFCE(t *testing.T, p Probe) string {
	t.Helper()
	script, err := InstallScript("xfce", p)
	if err != nil {
		t.Fatal(err)
	}
	return script
}

const provideXFCE = `
for tool in Xtigervnc dbus-run-session xkbcomp xprop startxfce4 xfwm4 xfce4-panel xfdesktop; do
    printf '#!/bin/sh\n' >"$PATH/$tool"
    chmod +x "$PATH/$tool"
done
`

func TestDesktopProbeActualServerCapabilities(t *testing.T) {
	b := newInstallBox(t)
	if err := os.WriteFile(filepath.Join(b.dir, "release"), []byte("ID=opensuse-tumbleweed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.fake("zypper", "exit 1")
	b.fake("Xvnc", "echo '-geometry WIDTHxHEIGHT' >&2")
	b.fake("gnome-shell", "echo '--wayland --nested --headless --x11' >&2")
	p := b.probe()
	if p.distro.gnomeMode() != gnomeX11 || !strings.Contains(optionFor(t, p, "kde").UnavailableReason, "DRI3") {
		t.Fatalf("expected software-only server and X11 GNOME, got %+v", p)
	}
	b.fake("Xtigervnc", "echo '-rendernode PATH' >&2")
	b.fake("gnome-shell", "echo '--no-x11 --devkit' >&2")
	p = b.probe()
	if p.distro.gnomeMode() != gnomeDevkit || strings.Contains(optionFor(t, p, "kde").UnavailableReason, "DRI3") {
		t.Fatalf("expected custom rendering server and headless GNOME, got %+v", p)
	}
	b.fake("gnome-shell", `case "$1" in
  --help) echo '--wayland --no-x11';;
  --version) echo 'GNOME Shell 49.10';;
esac`)
	if p := b.probe(); p.distro.gnomeMode() != gnomeGJS {
		t.Fatalf("expected GNOME 49 viewer, got %+v", p)
	}
}

func TestDesktopConcurrentInstallation(t *testing.T) {
	b := newInstallBox(t)
	b.tool("flock")
	b.fake("apt-get", `
( : >&9 ) 2>/dev/null && echo LEAK >>"$HOME/log"
[ "$DEBIAN_FRONTEND" = noninteractive ] || exit 1
case "$*" in
    *update*) echo update >>"$HOME/log"; exit 100;;
    *"install -y"*"xfce4"*) echo install >>"$HOME/log";;
    *) exit 2;;
esac
sleep 0.2
`+provideXFCE)
	const release = "ID=debian\nVERSION_ID=13\nPRETTY_NAME='Debian $(echo executed > marker)'\n"
	if err := os.WriteFile(filepath.Join(b.dir, "release"), []byte(release), 0o600); err != nil {
		t.Fatal(err)
	}
	p := b.probe()
	if p.Distribution != "Debian $(echo executed > marker)" || optionFor(t, p, "xfce").Installed {
		t.Fatalf("unexpected preinstall probe: %+v", p)
	}
	script := installXFCE(t, p)
	var cmds []*exec.Cmd
	for range 3 {
		cmd := b.command(script)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("concurrent install: %v", err)
		}
	}
	if log := b.read("log"); log != "update\ninstall\n" {
		t.Errorf("expected exactly one install and no lock descriptor leak, got %q", log)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "marker")); !os.IsNotExist(err) {
		t.Errorf("probe or installer executed an OS release field")
	}
	after := b.probe()
	if !optionFor(t, after, "xfce").Installed || installXFCE(t, after) != ":" {
		t.Errorf("second desktop would reinstall packages")
	}
}

func TestDesktopNoninteractiveInstall(t *testing.T) {
	for _, privilege := range []string{"sudo", "doas"} {
		t.Run(privilege, func(t *testing.T) {
			b := newInstallBox(t)
			b.fake("id", "echo 1000")
			b.fake(privilege, `[ "$1" = -n ] || exit 1
shift
[ "$1" != true ] || exit 0
echo "$1" >>"$HOME/log"
exec "$@"`)
			b.fake("dnf", `case "$*" in
  *install*tigervnc-x11-server*xfce4*) ;;
  *) echo "unexpected dnf arguments $*"; exit 1;;
esac
`+provideXFCE)
			if err := os.WriteFile(filepath.Join(b.dir, "release"), []byte("ID=fedora\nVERSION_ID=44\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			script := installXFCE(t, b.probe())
			out, err := b.command(script).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "==> Installing Xfce") {
				t.Fatalf("install: %v: %s", err, out)
			}
			if b.read("log") != "dnf\n" {
				t.Error("expected one privileged package command")
			}
		})
	}
}

func TestDesktopFailedInstall(t *testing.T) {
	b := newInstallBox(t)
	p := probeFor(t, "ID=alpine\nUSER=root\nHAVE=apk", false)
	script := installXFCE(t, p)
	for _, tt := range []struct{ manager, want string }{
		{"echo repo-failed >&2; exit 7", "repo-failed"},
		{"exit 0", "still missing"},
	} {
		b.fake("apk", tt.manager)
		out, err := b.command(script).CombinedOutput()
		if err == nil || !strings.Contains(string(out), tt.want) {
			t.Errorf("failed install: %v: %s", err, out)
		}
	}
	// Privileges can change after the probe. Never prompt for a password.
	b.fake("id", "echo 1000")
	if out, err := b.command(script).CombinedOutput(); err == nil || !strings.Contains(string(out), "needs root") {
		t.Errorf("missing privileges: %v: %s", err, out)
	}
}

func TestDesktopRHELRepositoryFailure(t *testing.T) {
	b := newInstallBox(t)
	b.fake("dnf", `echo "$*" >>"$HOME/log"; exit 1`)
	p := probeFor(t, "ID=rocky\nVERSION_ID=9.6\nUSER=user\nHAVE=dnf", true)
	if !p.UseRoot {
		t.Fatal("expected the backend to install as root")
	}
	out, err := b.command(installXFCE(t, p)).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "EPEL") {
		t.Errorf("missing repository guidance: %v: %s", err, out)
	}
	if log := b.read("log"); strings.Count(log, "\n") != 1 || strings.Contains(log, "epel") || strings.Contains(log, "enablerepo") {
		t.Errorf("unexpected repository changes: %q", log)
	}
}

func TestDesktopArchAvoidsPartialUpgrade(t *testing.T) {
	b := newInstallBox(t)
	p := probeFor(t, "ID=arch\nUSER=root\nHAVE=pacman", false)
	script := installXFCE(t, p)
	for _, installed := range []bool{true, false} {
		query := "exit 1"
		if installed {
			query = "echo mesa"
		}
		b.fake("pacman", `case "$*" in
    *-Sy*) exit 0;;
    *-Sp*) echo mesa; echo xfce4-session; exit 0;;
    "-Qq -- mesa xfce4-session") `+query+`; exit 1;;
    *"-S "*) echo install >>"$HOME/log";;
    *) echo "unexpected pacman arguments $*"; exit 2;;
esac
`+provideXFCE)
		out, err := b.command(script).CombinedOutput()
		if installed && (err == nil || !strings.Contains(string(out), "system upgrade")) {
			t.Errorf("expected upgrade refusal: %v: %s", err, out)
		}
		if !installed && err != nil {
			t.Errorf("new packages only: %v: %s", err, out)
		}
	}
	if log := b.read("log"); log != "install\n" {
		t.Errorf("unexpected installs: %q", log)
	}
}
