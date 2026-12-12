package deps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
)

// packages names each tool's package in each family. A family left out has
// none fleet trusts (RHEL's clones ship no docker, gh or clipboard tools).
var packages = map[string]map[Family]string{
	IDTmux:   {FamilyDebian: "tmux", FamilyFedora: "tmux", FamilyRHEL: "tmux", FamilyArch: "tmux", FamilySUSE: "tmux"},
	IDGH:     {FamilyDebian: "gh", FamilyFedora: "gh", FamilyArch: "github-cli", FamilySUSE: "gh"},
	IDDocker: {FamilyDebian: "docker.io", FamilyFedora: "moby-engine", FamilyArch: "docker", FamilySUSE: "docker"},
}

// buildx is docker's BuildKit plugin, which the devcontainer CLI builds
// features with. Not every release packages it: installed when there.
var buildx = map[Family]string{FamilyDebian: "docker-buildx", FamilyFedora: "docker-buildx", FamilyArch: "docker-buildx", FamilySUSE: "docker-buildx"}

// installCommand is the family's command that installs pkgs.
func installCommand(f Family, pkgs ...string) string {
	list := strings.Join(pkgs, " ")
	switch f {
	case FamilyDebian:
		return "DEBIAN_FRONTEND=noninteractive apt-get install -y " + list
	case FamilyFedora, FamilyRHEL:
		return "dnf install -y " + list
	case FamilyArch:
		// Arch supports no partial upgrade: syncing its databases is
		// upgrading the system.
		return "pacman -Syu --needed --noconfirm " + list
	case FamilySUSE:
		return "zypper --non-interactive install --no-recommends " + list
	}
	return ""
}

// scriptHead starts every script run as root: pkexec gives it an empty
// environment.
const scriptHead = "set -e\nexport PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin\n"

// packageScript installs tool id with the family's package manager; $1 is
// the user it's for. False when the family has no package for it.
func packageScript(id string, f Family) (string, bool) {
	pkg, ok := packages[id][f]
	if !ok {
		return "", false
	}
	var b strings.Builder
	b.WriteString(scriptHead)
	if f == FamilyDebian {
		b.WriteString("apt-get update\n")
	}
	b.WriteString(installCommand(f, pkg) + "\n")
	if id == IDDocker {
		if extra, ok := buildx[f]; ok {
			fmt.Fprintf(&b, "%s || echo 'No %s package here: docker builds without BuildKit.'\n", installCommand(f, extra), extra)
		}
		b.WriteString(`getent group docker >/dev/null || groupadd docker
usermod -aG docker "$1"
if [ -d /run/systemd/system ]; then systemctl enable --now docker; fi
`)
	}
	return b.String(), true
}

const devcontainerPackage = "@devcontainers/cli"

// npmScript installs the devcontainer CLI with this machine's npm, as root.
func npmScript(npm string) string {
	return scriptHead + fmt.Sprintf("export PATH=%s:$PATH\n%s install -g %s %s\n", shellquote.Single(filepath.Dir(npm)), shellquote.Single(npm), strings.Join(npmQuiet, " "), devcontainerPackage)
}

// npmQuiet keeps npm's adverts for itself out of an install's output.
var npmQuiet = []string{"--no-update-notifier", "--no-fund", "--no-audit"}

// libatomic is the package of libatomic.so.1, which Node.js's own builds
// load and a minimal system may lack. Arch has it in gcc-libs, always there.
var libatomic = map[Family]string{FamilyDebian: "libatomic1", FamilyFedora: "libatomic", FamilyRHEL: "libatomic", FamilySUSE: "libatomic1"}

// nodeScript unpacks the Node.js tarball $2 into /usr/local, as its own
// instructions do, and installs the devcontainer CLI with its npm.
func nodeScript(f Family, folder string) string {
	var b strings.Builder
	b.WriteString(scriptHead)
	if pkg, ok := libatomic[f]; ok {
		update := ""
		if f == FamilyDebian {
			update = "apt-get update && "
		}
		fmt.Fprintf(&b, "ldconfig -p | grep -q 'libatomic\\.so\\.1' || { %s%s; }\n", update, installCommand(f, pkg))
	}
	var excludes []string
	for _, name := range []string{"CHANGELOG.md", "LICENSE", "README.md"} {
		excludes = append(excludes, "--exclude="+shellquote.Single(folder+"/"+name))
	}
	fmt.Fprintf(&b, `tar -xzf "$2" -C /usr/local --strip-components=1 --no-same-owner %s
version=$(/usr/local/bin/node --version)
echo "Node.js $version is in /usr/local."
/usr/local/bin/npm install -g %s %s
`, strings.Join(excludes, " "), strings.Join(npmQuiet, " "), devcontainerPackage)
	return b.String()
}

// Summary says what Install runs for tool id on this system, for people;
// false when Install can't install it here and the tool's InstallURL is the
// way.
func Summary(id string, sys System) (string, bool) {
	switch sys.Family {
	case FamilyNone:
		return "", false
	case FamilyMac:
		return macSummary(id, sys)
	}
	if id == IDDevcontainer {
		if _, _, ok := nodeRelease(runtime.GOARCH); !ok {
			return "", false
		}
		return fmt.Sprintf("npm install -g %s, with Node.js %s from nodejs.org in /usr/local when this machine has no Node %s or newer", devcontainerPackage, nodeVersion, minNode), true
	}
	pkg, ok := packages[id][sys.Family]
	if !ok {
		return "", false
	}
	how := packageManager[sys.Family] + " installs " + pkg
	if sys.Family == FamilyArch {
		how = "pacman updates the system and installs " + pkg
	}
	if id == IDDocker {
		return "As root: " + how + ", adds you to the docker group and starts it", true
	}
	return "As root: " + how, true
}

// Starts reports whether tool id is already on this system and Install only
// starts it.
func Starts(id string, sys System) bool {
	return id == IDDocker && sys.Family == FamilyMac && sys.Engine.Path != ""
}

// ErrNoPrompt: no password prompt can be shown here (no pkexec, or no
// polkit agent to answer it).
var ErrNoPrompt = errors.New("no password prompt")

// ErrCancelled: the password prompt was dismissed.
var ErrCancelled = errors.New("the password prompt was dismissed")

// Result says how an install went on.
type Result struct {
	// Terminal, when set, is what's left to do: with no password prompt at
	// hand, the install goes on in a terminal, where sudo (or Homebrew) asks.
	Terminal *TerminalInstall
}

// TerminalInstall is an install left to run in a terminal.
type TerminalInstall struct {
	// Argv runs the install; it ends with the install's status and removes
	// Dir.
	Argv []string
	// Dir holds its files: remove it when Argv will never run.
	Dir string
}

// Install installs tool id on this machine, writing what it runs to out. On
// Linux it asks for root with pkexec, the desktop's own password prompt;
// where none can be shown, it leaves a command that runs sudo in a terminal.
// On macOS it installs with Homebrew.
func Install(ctx context.Context, id string, out io.Writer) (Result, error) {
	return installOn(ctx, DetectSystem(), id, out)
}

func installOn(ctx context.Context, sys System, id string, out io.Writer) (Result, error) {
	d, ok := lookup(id)
	if !ok {
		return Result{}, fmt.Errorf("fleet doesn't know a tool %q", id)
	}
	if _, ok := Summary(id, sys); !ok {
		return Result{}, fmt.Errorf("fleet can't install %s on this system: see %s", d.Name, d.InstallURL)
	}
	if sys.Family == FamilyMac {
		return installMac(ctx, d, sys, out)
	}
	me, err := user.Current()
	if err != nil {
		return Result{}, err
	}
	dir, err := os.MkdirTemp("", "fleet-install-*")
	if err != nil {
		return Result{}, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()

	var script string
	args := []string{me.Username}
	if id == IDDevcontainer {
		node := detectNode(ctx)
		switch {
		case node.npm != "" && node.userPrefix:
			fmt.Fprintf(out, "$ npm install -g %s\n", devcontainerPackage)
			return Result{}, runStreaming(ctx, append([]string{node.npm, "install", "-g"}, append(npmQuiet, devcontainerPackage)...), out)
		case node.npm != "":
			script = npmScript(node.npm)
		default:
			fmt.Fprintf(out, "This machine has no Node.js %s or newer, which the devcontainer CLI needs.\n", minNode)
			tarball, err := fetchNode(ctx, dir, runtime.GOARCH, out)
			if err != nil {
				return Result{}, err
			}
			folder, _, _ := nodeRelease(runtime.GOARCH)
			script, args = nodeScript(sys.Family, folder), append(args, tarball)
		}
	} else {
		script, _ = packageScript(id, sys.Family)
	}

	err = runAsRoot(ctx, script, args, out)
	if !errors.Is(err, ErrNoPrompt) {
		return Result{}, err
	}
	fmt.Fprintf(out, "No password prompt here: sudo asks for your password in the terminal.\n")
	argv, err := sudoScript(dir, d.Name, script, args)
	if err != nil {
		return Result{}, err
	}
	keep = true // the terminal's script removes it
	return Result{Terminal: &TerminalInstall{Argv: argv, Dir: dir}}, nil
}

// lookup finds tool id among those Check reports.
func lookup(id string) (Dependency, bool) {
	for _, d := range definitions() {
		if d.ID == id {
			return d, true
		}
	}
	return Dependency{}, false
}

// runAsRoot runs script with sh as root, with args as $1…: directly when
// this is root, by sudo when it asks no password, else by pkexec. A seam for
// tests.
var runAsRoot = func(ctx context.Context, script string, args []string, out io.Writer) error {
	argv := append([]string{"/bin/sh", "-c", script, "sh"}, args...)
	if os.Geteuid() == 0 {
		return runStreaming(ctx, argv, out)
	}
	if found("sudo") && exec.CommandContext(ctx, "sudo", "-n", "true").Run() == nil {
		return runStreaming(ctx, append([]string{"sudo", "-n"}, argv...), out)
	}
	if !found("pkexec") {
		return ErrNoPrompt
	}
	var seen bytes.Buffer
	err := runStreaming(ctx, append([]string{"pkexec"}, argv...), io.MultiWriter(out, &seen))
	return pkexecError(err, seen.String())
}

// pkexecError reads pkexec's own failures: 126 when the prompt was
// dismissed, 127 when it couldn't authorize, as when no agent answers.
func pkexecError(err error, output string) error {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	switch exit.ExitCode() {
	case 126:
		return ErrCancelled
	case 127:
		lower := strings.ToLower(output)
		if strings.Contains(lower, "authentication agent") {
			return ErrNoPrompt
		}
		if strings.Contains(lower, "not authorized") {
			return errors.New("this user may not run commands as root")
		}
	}
	return fmt.Errorf("the install failed: %w", err)
}

func runStreaming(ctx context.Context, argv []string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

// sudoScript writes script to dir with a script that runs it with sudo, for
// a terminal, and gives the command that runs that.
func sudoScript(dir, name, script string, args []string) ([]string, error) {
	installSh := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(installSh, []byte(script), 0o600); err != nil {
		return nil, err
	}
	return terminalScript(dir, name, "fleet is installing "+name+". sudo asks for your password.",
		"sudo /bin/sh "+shellquote.Single(installSh)+" "+quoteAll(args))
}

// quoteAll quotes args for sh, with spaces between.
func quoteAll(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = shellquote.Single(a)
	}
	return strings.Join(quoted, " ")
}

// terminalScript writes a script for a terminal to dir that says intro, runs
// command and says how it went, and gives the command that runs it. It ends
// with command's status and removes dir.
func terminalScript(dir, name, intro, command string) ([]string, error) {
	run := fmt.Sprintf(`#!/bin/sh
trap 'rm -rf %[4]s' EXIT
trap 'exit 129' HUP INT TERM
echo %[1]s
echo
if %[2]s; then
  echo
  echo %[3]s
else
  status=$?
  echo
  echo 'The install failed: see above.'
  exit "$status"
fi
`, shellquote.Single(intro), command, shellquote.Single(name+" is installed."), shellquote.Single(dir))
	runSh := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(runSh, []byte(run), 0o700); err != nil {
		return nil, err
	}
	return []string{"/bin/sh", runSh}, nil
}
