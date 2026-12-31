package server

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/redact"
	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The SSH backends concatenate argv into a login-shell command and collapse
// sh -c to its script. Quote every argument on that path, including a blank
// name, and keep /bin/sh as the interpreter of our own installation scripts.
func desktopCommand(inst *fleet.Instance, b backend.Backend, argv []string) *backend.Cmd {
	if inst.Backend == fleet.BackendCoder || inst.Backend == fleet.BackendCodespaces {
		words := []string{"exec"}
		for _, arg := range argv {
			words = append(words, shellquote.CommandWord(arg))
		}
		argv = []string{"sh", "-c", strings.Join(words, " ")}
	}
	if p, ok := b.(backend.PipeExecer); ok {
		return p.PipeExecCommand(inst.WorkspaceDir, argv)
	}
	return b.ExecCommandQuiet(inst.WorkspaceDir, argv)
}

func probeDesktop(ctx context.Context, inst *fleet.Instance, b backend.Backend) (desktop.Probe, error) {
	cmd := desktopCommand(inst, b, []string{"sh", "-c", desktop.ProbeScript()})
	out, _, err := desktopExec(ctx, cmd, 30*time.Second, "check desktop packages", nil)
	if err != nil {
		return desktop.Probe{}, err
	}
	root, ok := b.(backend.RootExecer)
	p, err := desktop.ParseProbe(string(out), ok && root.RootCapable())
	if err != nil {
		return desktop.Probe{}, status.Errorf(codes.FailedPrecondition, "check desktop packages: %v", err)
	}
	return p, nil
}

func installDesktop(ctx context.Context, inst *fleet.Instance, b backend.Backend, env string, p desktop.Probe, step func(string)) error {
	script, err := desktop.InstallScript(env, p)
	if err != nil {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	// Enforce the deadline in the instance too. Killing a host-side docker
	// exec alone can leave a package manager running and holding the lock.
	const budget = 45 * time.Minute
	bounded := fmt.Sprintf(`if command -v timeout >/dev/null 2>&1; then exec timeout -k 30 %d sh -c "$0"; else exec sh -c "$0"; fi`, int(budget/time.Second))
	argv := []string{"sh", "-c", bounded, script}
	var cmd *backend.Cmd
	if p.UseRoot {
		root, ok := b.(backend.RootExecer)
		if !ok || !root.RootCapable() {
			return status.Error(codes.FailedPrecondition, "the instance cannot install desktop packages as root")
		}
		// The pod's root class may inherit HOME from the image. Keep a
		// privileged install out of the ordinary user's .fleet directory.
		argv[2] = `HOME=$(awk -F: '$3 == 0 { print $6; exit }' /etc/passwd 2>/dev/null)
export HOME="${HOME:-/root}"
` + bounded
		cmd = root.RootExecCommand(inst.WorkspaceDir, argv)
	} else {
		cmd = desktopCommand(inst, b, argv)
	}
	_, exit, err := desktopExec(ctx, cmd, budget+time.Minute, "install desktop packages", step)
	if exit == 124 {
		return status.Errorf(codes.DeadlineExceeded, "desktop installation timed out after %s", budget)
	}
	return err
}

func runDesktopHelper(ctx context.Context, inst *fleet.Instance, b backend.Backend, argv []string, timeout time.Duration) ([]byte, error) {
	cmd := desktopCommand(inst, b, argv)
	out, exit, err := desktopExec(ctx, cmd, timeout, "desktop "+argv[2], nil)
	switch exit {
	case desktop.ExitNotFound:
		return nil, status.Error(codes.NotFound, status.Convert(err).Message())
	case desktop.ExitDuplicate:
		return nil, status.Error(codes.AlreadyExists, status.Convert(err).Message())
	}
	return out, err
}

// desktopExec keeps stdout separate for the helper's JSON and the probe's
// machine-readable output. Only an installer has a step function and sends
// progress from either channel. Never retain the full package-manager log.
func desktopExec(ctx context.Context, cmd *backend.Cmd, timeout time.Duration, op string, step func(string)) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, -1, status.FromContextError(err).Err()
	}
	out := &cappedBuffer{limit: 4 << 20}
	log := &desktopLog{step: step}
	cmd.Stdout, cmd.Stderr = out, log
	if step != nil {
		cmd.Stdout = log
	}
	// A grandchild may inherit one of the pipes after the exec itself ends.
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, -1, status.Errorf(codes.Unavailable, "%s: %v", op, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	stop()
	if ctx.Err() != nil {
		return nil, -1, status.FromContextError(ctx.Err()).Err()
	}
	if err != nil {
		reason := desktopText(log.buf.String())
		if reason == "" {
			reason = err.Error()
		}
		return nil, cmd.ProcessState.ExitCode(), status.Errorf(codes.Unavailable, "%s: %s", op, reason)
	}
	if out.Len() == out.limit {
		return nil, -1, status.Errorf(codes.ResourceExhausted, "%s: response too large", op)
	}
	return out.Bytes(), 0, nil
}

// desktopLog streams installer milestones as soon as their lines arrive and
// keeps only the final 4 KiB for diagnosing a failure. os/exec serializes
// writes because stdout and stderr use the very same writer.
type desktopLog struct {
	buf  bytes.Buffer
	next int
	step func(string)
	sent map[string]bool
}

func (l *desktopLog) Write(p []byte) (int, error) {
	l.buf.Write(p)
	for l.step != nil {
		line, _, ok := bytes.Cut(l.buf.Bytes()[l.next:], []byte("\n"))
		if !ok {
			break
		}
		l.next += len(line) + 1
		if text, ok := bytes.CutPrefix(line, []byte("==> ")); ok && len(text) <= 512 {
			if clean := desktopText(string(text)); clean != "" {
				l.step(clean)
			}
		} else if len(line) <= 1024 {
			l.packageProgress(strings.TrimSpace(string(line)))
		}
	}
	if extra := l.buf.Len() - 4096; extra > 0 {
		l.buf.Next(extra)
		l.next = max(0, l.next-extra)
	}
	return len(p), nil
}

// Long transactions can take minutes between script milestones. Report
// recognizable apt, dnf, apk, zypper and pacman phases once each, keeping
// source URLs and other potentially private package-manager output local.
func (l *desktopLog) packageProgress(line string) {
	var msg string
	switch {
	case strings.HasPrefix(line, "Get:"), strings.HasPrefix(line, "Downloading Packages"),
		strings.HasPrefix(line, "Retrieving package"):
		msg = "Downloading desktop packages"
	case strings.HasPrefix(line, "Unpacking "):
		msg = "Unpacking desktop packages"
	case strings.HasPrefix(line, "Installing "), strings.HasPrefix(line, "installing "),
		strings.Contains(line, ") Installing "), strings.Contains(line, "] Installing "):
		msg = "Installing desktop packages"
	case strings.HasPrefix(line, "Setting up "), strings.HasPrefix(line, "Running scriptlet"):
		msg = "Configuring desktop packages"
	default:
		return
	}
	if l.sent == nil {
		l.sent = make(map[string]bool)
	}
	if !l.sent[msg] {
		l.sent[msg] = true
		l.step(msg)
	}
}

var desktopURLCredentials = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s]+@`)

// Package-manager failures may include private repository credentials.
// The diagnostic tail can also start on a partial UTF-8 boundary or
// contain terminal control characters.
func desktopText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}
		return r
	}, redact.EnvText(s))
	return strings.TrimSpace(desktopURLCredentials.ReplaceAllString(s, "${1}[redacted]@"))
}
