package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/admiralmcp"
	"github.com/BenjaminBenetti/fleet-man/internal/agent"
	"github.com/BenjaminBenetti/fleet-man/internal/configutil"
	"github.com/BenjaminBenetti/fleet-man/internal/deps"
	"github.com/BenjaminBenetti/fleet-man/internal/devcontainersetup"
	"github.com/BenjaminBenetti/fleet-man/internal/doctor"
	"github.com/BenjaminBenetti/fleet-man/internal/editorlaunch"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
	"github.com/BenjaminBenetti/fleet-man/internal/mic"
	"github.com/BenjaminBenetti/fleet-man/internal/platform"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"github.com/BenjaminBenetti/fleet-man/internal/sshalias"
	"github.com/BenjaminBenetti/fleet-man/internal/theme"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
	"github.com/BenjaminBenetti/fleet-man/internal/version"
)

const (
	updateInterval = 10 * time.Minute
	releasesURL    = "https://api.github.com/repos/BenjaminBenetti/fleet-man/releases/"
	dotfilesPrompt = "Follow the instructions in https://raw.githubusercontent.com/BenjaminBenetti/Teeleport/main/SETUP_SKILL.md to help me set up Teeleport."
)

func doctorCommand() (*exec.Cmd, error) { return doctor.Command() }

func dotfilesAgentCommand() (*exec.Cmd, error) { return agent.CommandWithPrompt(dotfilesPrompt) }

func setupAgentCommand(remote string) (*exec.Cmd, error) { return devcontainersetup.Command(remote) }

// ---- releases ----------------------------------------------------------------

// releases watches for a newer fleet, and offers the running version's release
// notes once the daemon's state says nobody has seen them.
func (s *services) releases(ctx context.Context) {
	if version.Version == "" {
		return // a development build
	}
	go s.releaseNotes(ctx)
	t := time.NewTicker(updateInterval)
	defer t.Stop()
	for {
		var release struct {
			TagName string `json:"tag_name"`
		}
		if getJSON(ctx, releasesURL+"latest", &release) == nil && release.TagName != "" && release.TagName != version.Version {
			s.b.Retain("update", map[string]string{"version": release.TagName})
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *services) releaseNotes(ctx context.Context) {
	var st *fleetgrpc.State
	for st = s.b.link.lastState(); st == nil; st = s.b.link.lastState() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	if st.GetLastSeenVersion() == version.Version {
		return
	}
	var release struct {
		Body string `json:"body"`
	}
	if getJSON(ctx, releasesURL+"tags/"+version.Version, &release) == nil && release.Body != "" {
		s.b.Retain("releaseNotes", map[string]string{"version": version.Version, "body": release.Body})
	}
}

func getJSON(ctx context.Context, u string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

// ---- app ---------------------------------------------------------------------

type appInfo struct {
	Version   string `json:"version"`
	Platform  string `json:"platform"`
	Hostname  string `json:"hostname"`
	Home      string `json:"home"`
	MicClient string `json:"micClient"`
	FirstRun  bool   `json:"firstRun"`
	Agent     string `json:"agent"` // the coding agent found on this machine
	HasGH     bool   `json:"hasGh"`
	FleetDir  string `json:"fleetDir"`
	Tmux      bool   `json:"tmux"`
}

func (b *Bridge) appInfo() appInfo {
	host, _ := os.Hostname()
	home, _ := os.UserHomeDir()
	name, _, _ := agent.FindAgent()
	_, ghErr := exec.LookPath("gh")
	_, tmuxErr := exec.LookPath("tmux")
	return appInfo{
		Version: version.Version, Platform: runtime.GOOS, Hostname: host, Home: home,
		MicClient: mic.ClientName(), FirstRun: b.opts.FirstRun, Agent: name, HasGH: ghErr == nil,
		FleetDir: fleetpaths.Dir(), Tmux: tmuxErr == nil,
	}
}

type depView struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description"`
	InstallURL  string `json:"installUrl"`
	Required    bool   `json:"required"`
	Found       bool   `json:"found"`
	// Problem says why a tool on the PATH doesn't work yet.
	Problem string `json:"problem,omitempty"`
	// Install says what deps.install runs here; empty, Install opens
	// InstallURL instead.
	Install string `json:"install,omitempty"`
	// Start: the tool is here, and deps.install only starts it.
	Start bool `json:"start,omitempty"`
	// AI: deps.ai can have Claude Code install it (Claude Code is here).
	AI bool `json:"ai,omitempty"`
}

// installers says, for each tool, how this machine can install it.
type installers struct {
	sys    deps.System
	claude bool
}

func newInstallers() installers {
	_, claude := deps.ClaudePath()
	return installers{sys: deps.DetectSystem(), claude: claude}
}

func (in installers) view(v depView) depView {
	if v.ID == "" || v.Found {
		return v
	}
	v.Install, _ = deps.Summary(v.ID, in.sys)
	v.Start = deps.Starts(v.ID, in.sys)
	v.AI = in.claude && deps.CanAIInstall(v.ID)
	return v
}

func checkDeps() []depView {
	in := newInstallers()
	out := []depView{}
	for _, d := range deps.Check() {
		if d.TerminalUI {
			continue
		}
		out = append(out, in.view(depView{ID: d.ID, Name: d.Name, Description: d.Description, InstallURL: d.InstallURL, Required: d.Required, Found: d.Found, Problem: d.Problem}))
	}
	return out
}

func checkTools() []depView {
	in := newInstallers()
	out := []depView{}
	for _, d := range deps.CheckTools() {
		if d.TerminalUI {
			continue
		}
		out = append(out, in.view(depView{ID: d.ID, Name: d.Name, Description: d.Description, InstallURL: d.InstallURL, Found: d.Found}))
	}
	return out
}

// installDep and aiInstall are seams for tests.
var (
	installDep = deps.Install
	aiInstall  = deps.AIInstall
)

// waitingInstall is an install of tool id left for a terminal.
type waitingInstall struct {
	id string
	*deps.TerminalInstall
}

// leaveInstall keeps tool id's install for the deps-install local command,
// in place of one never run.
func (b *Bridge) leaveInstall(id string, t *deps.TerminalInstall) {
	b.waitingMu.Lock()
	defer b.waitingMu.Unlock()
	if b.waiting != nil {
		_ = os.RemoveAll(b.waiting.Dir)
	}
	b.waiting = &waitingInstall{id: id, TerminalInstall: t}
}

// takeInstall gives the command of tool id's install left for a terminal,
// once.
func (b *Bridge) takeInstall(id string) (*exec.Cmd, error) {
	b.waitingMu.Lock()
	defer b.waitingMu.Unlock()
	w := b.waiting
	if w == nil || w.id != id {
		return nil, fmt.Errorf("no install of %s is waiting: install it again", id)
	}
	b.waiting = nil
	return exec.Command(w.Argv[0], w.Argv[1:]...), nil
}

// installEvent is one event of deps.install: a line it ran or printed, or
// that it goes on in a terminal (the deps-install local command).
type installEvent struct {
	Line     string `json:"line,omitempty"`
	Terminal bool   `json:"terminal,omitempty"`
}

// lineEmitter turns an install's output into one event per line.
type lineEmitter struct {
	emit    func(installEvent)
	partial []byte
}

func (w *lineEmitter) Write(p []byte) (int, error) {
	w.partial = append(w.partial, p...)
	for {
		i := bytes.IndexAny(w.partial, "\r\n")
		if i < 0 {
			return len(p), nil
		}
		if line := strings.TrimRight(string(w.partial[:i]), " \t"); line != "" {
			w.emit(installEvent{Line: line})
		}
		w.partial = w.partial[i+1:]
	}
}

func (w *lineEmitter) flush() {
	if line := strings.TrimSpace(string(w.partial)); line != "" {
		w.emit(installEvent{Line: line})
	}
	w.partial = nil
}

// ---- logs ----------------------------------------------------------------------

// creationLog is what the daemon wrote while it last built the instance. It is
// on the daemon's host: empty for a remote one.
func creationLog(ref instanceRef) (string, error) {
	if fleetclient.IsRemote() {
		return "", nil
	}
	raw, err := os.ReadFile(fleetpaths.InstanceCreationLogPath(ref.Fleet, ref.Instance))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(raw), err
}

// ---- editor --------------------------------------------------------------------

type editorPlan struct {
	RemoteSSH    bool     `json:"remoteSsh"`
	NeedsInclude bool     `json:"needsInclude"`
	IncludeLine  string   `json:"includeLine"`
	HostPattern  string   `json:"hostPattern"`
	Proxy        string   `json:"proxy"`
	Manual       string   `json:"manual"`
	Argv         []string `json:"-"`
}

func (b *Bridge) resolveEditor(ctx context.Context, ref instanceRef) (editorlaunch.Launch, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	svc, err := b.link.service(ctx)
	if err != nil {
		return editorlaunch.Launch{}, err
	}
	return editorlaunch.Resolve(ctx, editorlaunch.Services{Target: svc, Local: editorlaunch.LocalDaemon}, ref.Fleet, ref.Instance)
}

func runEditor(l editorlaunch.Launch) error {
	if l.RemoteSSH() {
		if err := editorlaunch.CheckRemoteSSH(l.Argv[0]); err != nil {
			return err
		}
	}
	out, err := exec.Command(l.Argv[0], l.Argv[1:]...).CombinedOutput()
	if err != nil {
		if line := tui.LastLine(string(out)); line != "" {
			return fmt.Errorf("%w: %s", err, line)
		}
		return err
	}
	return nil
}

// ---- codespaces ------------------------------------------------------------------

type machine struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
}

// codespaceMachines asks GitHub, with this machine's gh, which machine types a
// repository's codespaces may use.
func codespaceMachines(ctx context.Context, remote string) ([]machine, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "api", "repos/"+tui.RepoFromRemote(remote)+"/codespaces/machines").Output()
	if err != nil {
		return nil, err
	}
	var resp struct {
		Machines []machine `json:"machines"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, err
	}
	return resp.Machines, nil
}

// mcpConfig is the mcp.json a client needs to reach this daemon's MCP server.
func (b *Bridge) mcpConfig(remote bool, publicURL string) (string, error) {
	if !remote {
		return tui.LocalMCPConfig(), nil
	}
	if publicURL == "" {
		return "", errors.New("No public URL yet — connect to the gateway first") //nolint:staticcheck // shown as is
	}
	return tui.RemoteMCPConfig(publicURL), nil
}

// webhookURL is the address deliveries for a webhook name go to.
func webhookURL(base, name string) string {
	base, name = strings.TrimRight(base, "/"), strings.TrimSpace(name)
	if base == "" || name == "" {
		return ""
	}
	return base + "/" + url.PathEscape(name)
}

func (b *Bridge) registerSystem() {
	b.on("app.info", func(*Call, json.RawMessage) (any, error) { return b.appInfo(), nil })
	b.on("app.quit", func(*Call, json.RawMessage) (any, error) {
		if b.opts.Quit != nil {
			go b.opts.Quit()
		}
		return nil, nil
	})
	b.on("app.relaunch", func(*Call, json.RawMessage) (any, error) {
		if b.opts.Relaunch == nil {
			return nil, errors.New("this GUI cannot restart itself")
		}
		go b.opts.Relaunch()
		return nil, nil
	})
	b.on("app.log", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ Message string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		b.logf("renderer: %s", p.Message)
		return nil, nil
	})
	b.on("deps.check", func(*Call, json.RawMessage) (any, error) { return checkDeps(), nil })
	b.on("deps.tools", func(*Call, json.RawMessage) (any, error) { return checkTools(), nil })
	// deps.install installs a tool on this machine, one at a time: two
	// package managers would fight over their lock.
	b.onStream("deps.install", func(c *Call, raw json.RawMessage) error {
		var p struct{ ID string }
		if err := bind(raw, &p); err != nil {
			return err
		}
		if !b.installing.TryLock() {
			return errors.New("another install is running")
		}
		defer b.installing.Unlock()
		out := &lineEmitter{emit: func(e installEvent) { _ = c.Emit(e) }}
		res, err := installDep(c.ctx, p.ID, out)
		out.flush()
		if err != nil {
			b.logf("install %s: %v", p.ID, err)
			return err
		}
		if res.Terminal != nil {
			b.leaveInstall(p.ID, res.Terminal)
			_ = c.Emit(installEvent{Terminal: true})
		}
		return nil
	})
	b.on("deps.ai", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ ID string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, aiInstall(p.ID)
	})

	b.on("prefs.get", func(*Call, json.RawMessage) (any, error) { return b.svc.prefs.load() })
	b.on("prefs.set", func(_ *Call, raw json.RawMessage) (any, error) {
		var p map[string]json.RawMessage
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, b.svc.prefs.set(p)
	})

	b.on("config.reload", func(c *Call, _ json.RawMessage) (any, error) { return b.svc.reloadConfig(c.ctx) })
	b.on("config.patch", func(c *Call, raw json.RawMessage) (any, error) { return b.svc.patchConfig(c.ctx, raw) })
	b.on("settings.patch", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Fleet string          `json:"fleet"`
			Patch json.RawMessage `json:"patch"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return b.svc.editSettings(c.ctx, p.Fleet, func(s *fleetgrpc.FleetSettings) error {
			return mergePatch(s.ProtoReflect(), p.Patch)
		})
	})
	// theme.* is the TUI's theme: a preference of this machine's daemon.
	b.on("theme.get", func(c *Call, _ json.RawMessage) (any, error) {
		name := ""
		err := b.link.local(c.ctx, armadaTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
			reply, err := svc.GetConfig(ctx, &fleetgrpc.GetConfigRequest{})
			name = reply.GetConfig().GetTheme().GetName()
			return err
		})
		type themeView struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
		}
		themes := []themeView{}
		for _, t := range theme.All() {
			themes = append(themes, themeView{t.Name, t.Kind()})
		}
		// An unknown name is drawn as the default theme.
		return map[string]any{"name": theme.Lookup(name).Name, "themes": themes}, err
	})
	b.on("theme.set", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct{ Name string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		// Not between the read and the write of another change of the config.
		b.svc.configMu.Lock()
		defer b.svc.configMu.Unlock()
		return nil, b.link.local(c.ctx, armadaTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
			reply, err := svc.GetConfig(ctx, &fleetgrpc.GetConfigRequest{})
			if err != nil {
				return err
			}
			cfg := reply.GetConfig()
			cfg.Theme = &fleetgrpc.ThemeSettings{Name: p.Name}
			_, err = svc.SetConfig(ctx, &fleetgrpc.SetConfigRequest{Config: cfg})
			return err
		})
	})

	b.on("url.open", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ URL string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, openExternal(p.URL)
	})
	b.on("daemon.restart", func(c *Call, _ json.RawMessage) (any, error) {
		ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
		defer cancel()
		return nil, fleetclient.RestartLocalServer(ctx)
	})
	b.on("daemon.reconnect", func(*Call, json.RawMessage) (any, error) { b.link.reconnect(); return nil, nil })
	b.on("daemon.token", func(*Call, json.RawMessage) (any, error) {
		token := fleetclient.BearerToken()
		if token == "" {
			return nil, errors.New("No bearer token found (set FLEET_TOKEN or ~/.fleet/mcp.token)") //nolint:staticcheck // shown as is
		}
		return map[string]string{"token": token}, nil
	})
	b.on("mcp.yapManStatus", func(*Call, json.RawMessage) (any, error) {
		return admiralmcp.CheckYapMan(), nil
	})
	b.on("mcp.config", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Remote    bool   `json:"remote"`
			PublicURL string `json:"publicUrl"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		body, err := b.mcpConfig(p.Remote, p.PublicURL)
		return map[string]string{"json": body}, err
	})
	b.on("webhook.url", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ Base, Name string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return map[string]string{"url": webhookURL(p.Base, p.Name)}, nil
	})
	b.on("logs.creation", func(_ *Call, raw json.RawMessage) (any, error) {
		var p instanceRef
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		text, err := creationLog(p)
		return map[string]string{"text": text}, err
	})
	b.on("codespaces.machines", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct{ Remote string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		list, err := codespaceMachines(c.ctx, p.Remote)
		out := []map[string]string{}
		for _, m := range list {
			out = append(out, map[string]string{"name": m.Name, "displayName": m.DisplayName})
		}
		return map[string]any{"machines": out}, err
	})
	b.on("mic.devices", func(*Call, json.RawMessage) (any, error) {
		list, err := mic.Devices()
		out := []map[string]string{}
		for _, d := range list {
			out = append(out, map[string]string{"id": d.ID, "label": d.Label})
		}
		if err != nil {
			return map[string]any{"devices": out, "error": mic.Describe(err)}, nil
		}
		return map[string]any{"devices": out}, nil
	})
	b.on("releaseNotes.dismiss", func(c *Call, _ json.RawMessage) (any, error) {
		b.Forget("releaseNotes")
		b.Broadcast("releaseNotes", nil)
		return nil, b.link.call(c.ctx, mutationTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
			_, err := svc.SetLastSeenVersion(ctx, &fleetgrpc.SetLastSeenVersionRequest{Version: version.Version})
			return err
		})
	})

	b.on("editor.open", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			AllowInclude bool `json:"allowInclude"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		l, err := b.resolveEditor(c.ctx, p.instanceRef)
		if err != nil {
			return nil, err
		}
		plan := editorPlan{
			RemoteSSH: l.RemoteSSH(), NeedsInclude: l.NeedsInclude,
			IncludeLine: sshalias.IncludeLine, HostPattern: sshalias.HostPattern, Proxy: sshalias.ProxySubcommand,
		}
		if l.RemoteSSH() && l.NeedsInclude {
			plan.Manual = editorlaunch.ManualSteps(l)
			if !p.AllowInclude {
				return plan, nil
			}
			if err := editorlaunch.AddInclude(); err != nil {
				return nil, fmt.Errorf("could not add the Include to ~/.ssh/config: %w", err)
			}
			plan.NeedsInclude = false
		}
		return plan, runEditor(l)
	})

	b.on("browser.plan", func(c *Call, raw json.RawMessage) (any, error) {
		var p instanceRef
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return b.svc.browsers.plan(c.ctx, p)
	})
	b.on("browser.open", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Replace       bool             `json:"replace"`
			TargetPort    *int             `json:"targetPort"`
			ForwardedFrom *int             `json:"forwardedFrom"`
			Target        *instanceVersion `json:"target"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		target, err := browserPortURL(p.TargetPort, p.ForwardedFrom)
		if err != nil {
			return nil, err
		}
		port, err := b.svc.browsers.open(c.ctx, p.instanceRef, p.Replace, target, p.Target)
		return map[string]int{"port": port}, err
	})

	b.on("forward.add", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Local     int  `json:"local"`
			Remote    int  `json:"remote"`
			HalfClose bool `json:"halfClose"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, b.svc.addForward(c.ctx, p.instanceRef, p.Local, p.Remote, p.HalfClose)
	})
	b.on("forward.remove", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			instanceRef
			Local int `json:"local"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		defer b.svc.pushForwards()
		return nil, b.svc.forwards.Remove(p.key(), p.Local)
	})
	b.on("forward.removeAll", func(_ *Call, raw json.RawMessage) (any, error) {
		var p instanceRef
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		b.svc.forwards.RemoveAll(p.key())
		b.svc.pushForwards()
		return nil, nil
	})

	b.on("terminal.external", func(c *Call, raw json.RawMessage) (any, error) {
		var p instanceRef
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, b.externalTerminal(c.ctx, p)
	})

	b.on("copy.decide", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ ID, Answer string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, b.svc.copies.decide(p.ID, p.Answer)
	})
	b.on("copy.run", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct{ Src, Dst copyEnd }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		res, err := b.svc.copies.copy(c.ctx, p.Src.resolved(), p.Dst.resolved(), tui.DelegatedCopyPolicy())
		return map[string]any{"path": res.DestPath, "written": res.Written}, err
	})
	b.on("hostKey.respond", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			ID     string
			Accept bool
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, b.svc.hostKeys.respond(p.ID, p.Accept)
	})
	b.registerArmada()
}

// copyEnd is one end of a copy the user drags: a path on this machine or in an
// instance.
type copyEnd struct {
	instanceRef
	Path string `json:"path"`
}

func (e copyEnd) resolved() fleetclient.ResolvedEndpoint {
	return fleetclient.ResolvedEndpoint{Local: e.Instance == "", Fleet: e.Fleet, Instance: e.Instance, Path: e.Path}
}

func (b *Bridge) registerArmada() {
	type urlParam struct {
		URL   string `json:"url"`
		Key   string `json:"key"`
		Token string `json:"token"`
		On    bool   `json:"on"`
	}
	on := func(name string, fn func(c *Call, p urlParam) (any, error)) {
		b.on(name, func(c *Call, raw json.RawMessage) (any, error) {
			var p urlParam
			if err := bind(raw, &p); err != nil {
				return nil, err
			}
			return fn(c, p)
		})
	}
	a := b.svc.armada
	on("armada.reload", func(c *Call, _ urlParam) (any, error) { return nil, a.reload(c.ctx) })
	on("armada.pingAll", func(*Call, urlParam) (any, error) { a.pingAll(); return nil, nil })
	on("armada.ping", func(c *Call, p urlParam) (any, error) {
		e, ok := a.entry(p.Key)
		if !ok {
			return nil, errors.New("that fleet is not in the armada any more")
		}
		a.b.svc.hostKeys.forget(e.URL)
		if pinged, err := a.ping(c.ctx, e, true); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name, err)
		} else if !pinged {
			return map[string]string{"message": ""}, nil
		}
		if e.Current {
			return map[string]string{"message": "Connected to " + e.Name}, nil
		}
		return map[string]string{"message": e.Name + " is reachable"}, nil
	})
	on("armada.add", func(c *Call, p urlParam) (any, error) {
		msg, err := a.add(c.ctx, p.URL, p.Token)
		return map[string]string{"message": msg}, err
	})
	on("armada.remove", func(c *Call, p urlParam) (any, error) { return nil, a.remove(c.ctx, p.URL) })
	on("armada.agent", func(c *Call, p urlParam) (any, error) { return nil, a.setAgent(c.ctx, p.URL, p.On) })
	on("armada.switch", func(_ *Call, p urlParam) (any, error) {
		msg, err := a.switchTo(p.Key)
		return map[string]string{"message": msg}, err
	})
	b.on("armada.order", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct{ URLs []string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, a.order(c.ctx, p.URLs)
	})
}

// externalTerminal opens a plain shell on the instance in a terminal window of
// the desktop.
func (b *Bridge) externalTerminal(ctx context.Context, ref instanceRef) error {
	cfg, err := b.svc.currentConfig(ctx)
	if err != nil {
		return err
	}
	argv := tui.FreshShellCommand(protoconv.ConfigFromProto(cfg, configutil.DefaultConfig()))
	if fleetclient.IsRemote() {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		return platform.OpenTerminal(append([]string{self, "shell", ref.key(), "--"}, argv...))
	}
	var reply *fleetgrpc.ResolveExecCommandReply
	err = b.link.call(ctx, execResolveTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) (err error) {
		reply, err = svc.ResolveExecCommand(ctx, &fleetgrpc.ResolveExecCommandRequest{
			Fleet: ref.Fleet, Instance: ref.Instance, Argv: argv, Attach: true,
		})
		return err
	})
	if err != nil {
		return err
	}
	return platform.OpenTerminal(reply.GetArgv())
}

// guiDir is the GUI's directory under ~/.fleet.
func guiDir() string { return filepath.Join(fleetpaths.Dir(), "gui") }
