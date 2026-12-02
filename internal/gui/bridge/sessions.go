package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/execstream"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
)

// instanceCommandTimeout bounds one script run inside an instance.
const instanceCommandTimeout = 30 * time.Second

// runScript runs a shell script in an instance and folds a failure into its
// reason: the last line it printed.
func (b *Bridge) runScript(ctx context.Context, ref instanceRef, script string) (string, error) {
	return b.runScriptWithin(ctx, ref, script, instanceCommandTimeout)
}

// runScriptWithin is runScript with its own time limit.
func (b *Bridge) runScriptWithin(ctx context.Context, ref instanceRef, script string, limit time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	svc, err := b.link.service(ctx)
	if err != nil {
		return "", err
	}
	out, code, err := execstream.Output(ctx, svc, ref.Fleet, ref.Instance, []string{"sh", "-c", script})
	if err != nil {
		return string(out), err
	}
	if code != 0 {
		if reason := tui.LastLine(string(out)); reason != "" {
			return string(out), fmt.Errorf("exit status %d: %s", code, reason)
		}
		return string(out), fmt.Errorf("exit status %d", code)
	}
	return string(out), nil
}

// groupMembers lists the live sessions of a group. No tmux server is no
// sessions.
func (b *Bridge) groupMembers(ctx context.Context, ref instanceRef, group string) ([]string, error) {
	out, err := b.runScript(ctx, ref, `tmux list-sessions -F "#{session_name}" 2>/dev/null || true`)
	if err != nil {
		return nil, err
	}
	sanitized := tui.SanitizeSessionName(ref.Instance)
	var names []string
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		if name != "" && tui.SessionInGroup(sanitized, name, group) {
			names = append(names, name)
		}
	}
	return names, nil
}

func exactTarget(session string) string { return shellquote.Single("=" + session) }

// frontScript lists a pane's foreground programs. tmux knows only the one that
// leads them, which is the shell for what "sh -c" runs.
const frontScript = `c=$(tmux display-message -p -t %s '#{pane_tty} #{pane_current_command}' 2>&1) || { echo "$c"; exit 1; }
tty=${c%%%% *}
ps -o stat=,comm= -t "${tty#/dev/}" 2>/dev/null | awk '$1 ~ /\+/ { print $2 }'
echo "${c#* }"`

func validSessionName(name string) error {
	if name == "" {
		return errors.New("Name cannot be empty") //nolint:staticcheck // shown as is
	}
	if strings.Contains(name, "~") {
		return errors.New("a session name cannot contain ~")
	}
	return nil
}

func (b *Bridge) registerSessions() {
	// The scripts that create sessions install tmux when it is missing, which
	// takes as long as the install does.
	b.on("session.create", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Session string `json:"session"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		_, err := b.runScriptWithin(c.ctx, p.instanceRef, tui.NewSessionScript(p.Session), tmuxInstallTimeout)
		return nil, err
	})
	b.on("session.preset", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Sessions []string `json:"sessions"`
			Commands []string `json:"commands"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		if len(p.Sessions) == 0 {
			return nil, errors.New("the layout has no panes")
		}
		_, err := b.runScriptWithin(c.ctx, p.instanceRef, tui.PresetSessionScript(p.Sessions, p.Commands), tmuxInstallTimeout)
		return nil, err
	})
	b.on("session.rename", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			From string `json:"from"`
			To   string `json:"to"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		to := tui.SanitizeSessionName(strings.TrimSpace(p.To))
		if err := validSessionName(strings.TrimSpace(p.To)); err != nil {
			return nil, err
		}
		_, err := b.runScript(c.ctx, p.instanceRef, fmt.Sprintf("tmux rename-session -t %s %s 2>&1", exactTarget(p.From), shellquote.Single(to)))
		return map[string]string{"name": to}, err
	})
	// session.move takes a session into a group: to is its whole new name.
	b.on("session.move", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			From string `json:"from"`
			To   string `json:"to"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(p.To, tui.GroupSessionName(tui.SanitizeSessionName(p.Instance), "")) || tui.SanitizeSessionName(p.To) != p.To {
			return nil, fmt.Errorf("%q is not a session of %s", p.To, p.key())
		}
		_, err := b.runScript(c.ctx, p.instanceRef, fmt.Sprintf("tmux rename-session -t %s %s 2>&1", exactTarget(p.From), shellquote.Single(p.To)))
		return nil, err
	})
	b.on("session.renameGroup", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			From string `json:"from"`
			To   string `json:"to"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		if err := validSessionName(strings.TrimSpace(p.To)); err != nil {
			return nil, err
		}
		to := tui.SanitizeSessionName(strings.TrimSpace(p.To))
		if to == p.From {
			return map[string]any{"group": to, "sessions": map[string]string{}}, nil
		}
		taken, err := b.groupMembers(c.ctx, p.instanceRef, to)
		if err != nil {
			return nil, err
		}
		if len(taken) > 0 {
			return nil, fmt.Errorf("a session named %s already exists", to)
		}
		names, err := b.groupMembers(c.ctx, p.instanceRef, p.From)
		if err != nil {
			return nil, err
		}
		sanitized := tui.SanitizeSessionName(p.Instance)
		oldPrefix, newPrefix := tui.GroupSessionName(sanitized, p.From), tui.GroupSessionName(sanitized, to)
		renamed := map[string]string{}
		for _, name := range names {
			next := newPrefix + name[len(oldPrefix):]
			if _, err := b.runScript(c.ctx, p.instanceRef, fmt.Sprintf("tmux rename-session -t %s %s 2>&1", exactTarget(name), shellquote.Single(next))); err != nil {
				return nil, err
			}
			renamed[name] = next
		}
		return map[string]any{"group": to, "sessions": renamed}, nil
	})
	// The programs in front, by their names in the instance.
	b.on("session.commands", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Session string `json:"session"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		out, err := b.runScript(c.ctx, p.instanceRef, fmt.Sprintf(frontScript, shellquote.Single("="+p.Session+":")))
		return map[string][]string{"commands": strings.Fields(out)}, err
	})
	b.on("session.kill", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Session string `json:"session"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		_, err := b.runScript(c.ctx, p.instanceRef, fmt.Sprintf("tmux has-session -t %[1]s 2>/dev/null || exit 0; tmux kill-session -t %[1]s 2>&1", exactTarget(p.Session)))
		return nil, err
	})
	b.on("session.killGroup", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Group string `json:"group"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		names, err := b.groupMembers(c.ctx, p.instanceRef, p.Group)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if _, err := b.runScript(c.ctx, p.instanceRef, fmt.Sprintf("tmux kill-session -t %s 2>&1", exactTarget(name))); err != nil {
				return nil, err
			}
		}
		return map[string]int{"killed": len(names)}, nil
	})
	b.on("session.ship", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Session string `json:"session"`
			URL     string `json:"url"`
			Tool    string `json:"tool"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		_, err := b.runScriptWithin(c.ctx, p.instanceRef, tui.ShipSessionScript(p.Session, p.URL, p.Tool), tmuxInstallTimeout)
		return nil, err
	})
	// session.login starts (or finds) the session an agent tool's login runs
	// in, and returns its name.
	b.on("session.login", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Tool string `json:"tool"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		tool, ok := fleet.LoginToolNamed(p.Tool)
		if !ok {
			return nil, fmt.Errorf("unknown login tool %q", p.Tool)
		}
		session := tui.ResolveSessionName(p.Instance, "login-"+tool.Tool)
		_, err := b.runScriptWithin(c.ctx, p.instanceRef, tui.LoginSessionScript(session, tool), tmuxInstallTimeout)
		return map[string]string{"session": session, "name": tool.Name}, err
	})
}
