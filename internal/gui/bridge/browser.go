package bridge

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/platform"
	"github.com/BenjaminBenetti/fleet-man/internal/portforward"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
)

const (
	execResolveTimeout    = 10 * time.Second
	browserPrepareTimeout = 3 * time.Minute
)

// browsers opens this machine's browser on instances, each behind a proxy
// that resolves localhost inside the instance.
type browsers struct {
	b *Bridge
	s *services

	mu sync.Mutex
	// active is the instance each running browser's profile is proxied to.
	active map[string]string
}

func newBrowsers(b *Bridge, s *services) *browsers {
	return &browsers{b: b, s: s, active: map[string]string{}}
}

func (br *browsers) reset() {
	br.mu.Lock()
	defer br.mu.Unlock()
	br.active = map[string]string{}
}

// browserPlan is what opening an instance's browser needs from the user first.
type browserPlan struct {
	// Choose: the project has both a landing page and an initialUrl, and the
	// fleet has no recorded preference.
	Choose bool `json:"choose"`
	// Switch: the profile's browser is running for another instance.
	Switch bool `json:"switch"`
	// AutoSwitch: switch it without asking.
	AutoSwitch bool   `json:"autoSwitch"`
	InitialURL string `json:"initialUrl"`
}

type instanceRef struct {
	Fleet    string `json:"fleet"`
	Instance string `json:"instance"`
}

func (r instanceRef) key() string { return r.Fleet + "/" + r.Instance }

func (br *browsers) dataDir(ref instanceRef) string {
	br.s.cfgMu.Lock()
	multiple := br.s.config.GetBrowser().GetMultipleBrowsersPerFleet()
	br.s.cfgMu.Unlock()
	return tui.BrowserDataDir(ref.Fleet, ref.Instance, multiple)
}

func (br *browsers) plan(ctx context.Context, ref instanceRef) (browserPlan, error) {
	if err := br.running(ref); err != nil {
		return browserPlan{}, err
	}
	var plan browserPlan
	f := fleetNamed(br.b.link.lastState(), ref.Fleet)
	if s := f.GetSettings(); s == nil || s.PreferFleetLaunch == nil {
		_ = br.b.link.call(ctx, execResolveTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
			reply, err := svc.GetBrowserConfig(ctx, &fleetgrpc.GetBrowserConfigRequest{Fleet: ref.Fleet, Instance: ref.Instance})
			if err == nil && reply.GetInitialUrl() != "" && reply.GetHasLanding() {
				plan.Choose, plan.InitialURL = true, reply.GetInitialUrl()
			}
			return err
		})
	}
	if tui.BrowserRunning(br.dataDir(ref)) {
		br.s.cfgMu.Lock()
		cfg := br.s.config.GetBrowser()
		plan.Switch = true
		plan.AutoSwitch = !cfg.GetMultipleBrowsersPerFleet() && cfg.GetAutoSwitch()
		br.s.cfgMu.Unlock()
	}
	return plan, nil
}

func (br *browsers) running(ref instanceRef) error {
	f := fleetNamed(br.b.link.lastState(), ref.Fleet)
	if f == nil {
		return fmt.Errorf("Fleet no longer exists") //nolint:staticcheck // shown to the user as is
	}
	for _, i := range f.GetInstances() {
		if i.GetName() == ref.Instance {
			if i.GetStatus() != fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING {
				return fmt.Errorf("Instance must be running to open browser") //nolint:staticcheck // shown to the user as is
			}
			return nil
		}
	}
	return fmt.Errorf("Instance no longer exists: %s", ref.key()) //nolint:staticcheck // shown to the user as is
}

// browserPortURL leaves the configured landing page alone unless the user
// clicked a specific application port. The browser proxy resolves localhost
// inside the instance.
func browserPortURL(port, forwardedFrom *int) (string, error) {
	if port == nil {
		return "", nil
	}
	if *port < 1 || *port > 65535 {
		return "", fmt.Errorf("invalid application port %d", *port)
	}
	// The ephemeral loopback port tells us nothing about the protocol.
	service := *port
	if forwardedFrom != nil {
		service = *forwardedFrom
		if service < 1 || service > 65535 {
			return "", fmt.Errorf("invalid forwarded port %d", service)
		}
	}
	scheme := "http"
	if service == 443 || service == 8443 {
		scheme = "https"
	}
	return fmt.Sprintf("%s://localhost:%d", scheme, *port), nil
}

// open prepares the proxy and opens (or, with replace, restarts) the browser.
func (br *browsers) open(ctx context.Context, ref instanceRef, replace bool, target string, version *instanceVersion) (int, error) {
	if err := br.b.link.checkInstance(version, ref); err != nil {
		return 0, err
	}
	if err := br.running(ref); err != nil {
		return 0, err
	}
	dataDir := br.dataDir(ref)
	prefer := false
	if target == "" {
		prefer = fleetNamed(br.b.link.lastState(), ref.Fleet).GetSettings().GetPreferFleetLaunch()
	}
	if replace {
		if err := tui.StopBrowser(dataDir); err != nil {
			return 0, fmt.Errorf("stop existing browser: %w", err)
		}
	}
	req := &fleetgrpc.PrepareBrowserRequest{Fleet: ref.Fleet, Instance: ref.Instance, PreferFleetLaunch: prefer}
	if target != "" {
		req.TargetUrl = &target
	}
	initialURL := ""
	var dial portforward.TargetDialer
	err := br.b.link.call(ctx, browserPrepareTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
		if err := br.b.link.checkInstance(version, ref); err != nil {
			return err
		}
		reply, err := svc.PrepareBrowser(ctx, req)
		initialURL = reply.GetInitialUrl()
		// Use the same connection even if a switch races the reply.
		dial = portforward.NewGRPCTarget(svc, ref.Fleet, ref.Instance, tui.BrowserProxyPort, portforward.TargetOptions{})
		return err
	})
	if err != nil {
		return 0, err
	}
	if err := br.b.link.checkInstance(version, ref); err != nil {
		return 0, err
	}
	port, found := br.s.forwards.FindBrowserProxy(ref.key())
	if !found {
		if port, err = br.s.forwards.AddBrowserProxy(ref.key(), tui.BrowserProxyPort, dial); err != nil {
			return 0, fmt.Errorf("port forward: %w", err)
		}
		br.s.pushForwards()
	}
	if err := tui.LaunchBrowser(port, dataDir, initialURL); err != nil {
		return 0, fmt.Errorf("launch browser: %w", err)
	}
	br.mu.Lock()
	br.active[dataDir] = ref.key()
	br.mu.Unlock()
	return port, nil
}

// browserOpen honours a page an in-instance process asked the user's browser
// to show.
func (s *services) browserOpen(ev *fleetgrpc.BrowserOpen) {
	if ev.GetUrl() == "" || ev.GetFleet() == "" || ev.GetInstance() == "" {
		return
	}
	ref := instanceRef{Fleet: ev.GetFleet(), Instance: ev.GetInstance()}
	go func() {
		dataDir := s.browsers.dataDir(ref)
		s.browsers.mu.Lock()
		owner := s.browsers.active[dataDir]
		s.browsers.mu.Unlock()
		replace := tui.BrowserRunning(dataDir) && owner != ref.key()
		if port, err := s.browsers.open(s.ctx, ref, replace, ev.GetUrl(), nil); err != nil {
			s.b.Notify("error", "Browser proxy error: %s", toWireError(err).Message)
		} else {
			s.b.Notify("success", "Browser opened (proxy on localhost:%d)", port)
		}
	}()
}

// ---- port forwards -----------------------------------------------------------

// forwardView is one forward as the renderer shows it.
type forwardView struct {
	Local        int    `json:"local"`
	Remote       int    `json:"remote"`
	BrowserProxy bool   `json:"browserProxy"`
	HalfClose    bool   `json:"halfClose"`
	Label        string `json:"label"`
}

// pushForwards tells renderers every live forward, by instance.
func (s *services) pushForwards() {
	out := map[string][]forwardView{}
	for key, list := range s.forwards.ListAll() {
		for _, f := range list {
			out[key] = append(out[key], forwardView{
				Local: f.LocalPort, Remote: f.RemotePort, BrowserProxy: f.BrowserProxy, HalfClose: f.HalfClose, Label: f.Label(),
			})
		}
	}
	s.b.Retain("forwards", out)
}

func (s *services) dialer(ctx context.Context, ref instanceRef, port int, halfClose bool) (portforward.TargetDialer, error) {
	ctx, cancel := context.WithTimeout(ctx, execResolveTimeout)
	defer cancel()
	svc, err := s.b.link.service(ctx)
	if err != nil {
		return nil, err
	}
	return portforward.NewGRPCTarget(svc, ref.Fleet, ref.Instance, port, portforward.TargetOptions{HalfClose: halfClose}), nil
}

func (s *services) addForward(ctx context.Context, ref instanceRef, local, remote int, halfClose bool) error {
	if local < 1 || local > 65535 {
		return fmt.Errorf("invalid local port \"%d\"", local)
	}
	if remote < 1 || remote > 65535 {
		return fmt.Errorf("invalid remote port \"%d\"", remote)
	}
	dial, err := s.dialer(ctx, ref, remote, halfClose)
	if err != nil {
		return err
	}
	if err := s.forwards.Add(ref.key(), portforward.Forward{LocalPort: local, RemotePort: remote, HalfClose: halfClose}, dial); err != nil {
		return err
	}
	s.pushForwards()
	return nil
}

// openExternal opens an http(s) URL with the user's default browser.
func openExternal(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("refusing to open non-http(s) URL")
	}
	cmd, err := platform.OpenCommand(u.String())
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("Could not open browser: %w", err) //nolint:staticcheck // shown to the user as is
	}
	go func(c *exec.Cmd) { _ = c.Wait() }(cmd)
	return nil
}
