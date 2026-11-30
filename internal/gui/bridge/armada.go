package bridge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
	"google.golang.org/protobuf/proto"
)

const (
	armadaTimeout = 15 * time.Second
	armadaRecheck = 30 * time.Second
)

// armada is the registry of remote daemons, which the LOCAL daemon keeps, and
// the switch between them.
type armada struct {
	b    *Bridge
	boot []endpoint // the endpoints this process was started with

	mu      sync.Mutex
	remotes []*fleetgrpc.ArmadaRemote
	loaded  bool
	loadErr string
	status  map[string]remoteStatus
	pinging map[string]bool
	saving  bool
}

// remoteStatus is the last known reachability of a remote.
type remoteStatus struct {
	State  string `json:"state"` // "" | pinging | connected | error
	Detail string `json:"detail,omitempty"`
}

// armadaEntry is one daemon the user can switch to.
type armadaEntry struct {
	Key          string       `json:"key"`
	Name         string       `json:"name"`
	Kind         string       `json:"kind"`
	URL          string       `json:"url,omitempty"`
	Badge        string       `json:"badge,omitempty"`
	Env          bool         `json:"env,omitempty"`
	Current      bool         `json:"current,omitempty"`
	Registered   bool         `json:"registered,omitempty"`
	ForwardAgent bool         `json:"forwardAgent,omitempty"`
	Status       remoteStatus `json:"status"`
	token        string
}

func newArmada(b *Bridge) *armada {
	a := &armada{b: b, status: map[string]remoteStatus{}, pinging: map[string]bool{}}
	if v := os.Getenv(fleetclient.EnvGateway); v != "" {
		a.boot = append(a.boot, endpoint{Kind: "gateway", URL: v, Key: v, Token: os.Getenv(fleetclient.EnvToken)})
	}
	if v := os.Getenv(fleetclient.EnvSSH); v != "" {
		a.boot = append(a.boot, endpoint{Kind: "ssh", URL: v, Key: v})
	}
	if v := os.Getenv(fleetclient.EnvServer); v != "" {
		a.boot = append(a.boot, endpoint{Kind: "server", URL: v, Key: "server:" + v})
	}
	return a
}

// run keeps the registry current.
func (a *armada) run(ctx context.Context) {
	t := time.NewTicker(armadaRecheck)
	defer t.Stop()
	for {
		a.mu.Lock()
		saving := a.saving
		a.mu.Unlock()
		if !saving {
			_ = a.reload(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *armada) reload(ctx context.Context) error {
	var remotes []*fleetgrpc.ArmadaRemote
	err := a.b.link.local(ctx, armadaTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
		reply, err := svc.GetArmada(ctx, &fleetgrpc.GetArmadaRequest{})
		remotes = reply.GetRemotes()
		return err
	})
	a.mu.Lock()
	if a.saving {
		// The change being saved knows better.
		a.mu.Unlock()
		return nil
	}
	if err != nil {
		a.loadErr = toWireError(err).Message
	} else {
		a.remotes, a.loaded, a.loadErr = remotes, true, ""
	}
	a.mu.Unlock()
	a.publish()
	a.b.svc.agent.sync()
	return err
}

// edit is a read-modify-write of the registry.
func (a *armada) edit(ctx context.Context, fn func([]*fleetgrpc.ArmadaRemote) ([]*fleetgrpc.ArmadaRemote, error)) error {
	a.mu.Lock()
	if a.saving {
		a.mu.Unlock()
		return errors.New("another change to the remote fleets is still being saved")
	}
	a.saving = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.saving = false
		a.mu.Unlock()
	}()
	err := a.b.link.local(ctx, armadaTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
		cur, err := svc.GetArmada(ctx, &fleetgrpc.GetArmadaRequest{})
		if err != nil {
			return err
		}
		next, err := fn(cur.GetRemotes())
		if err != nil {
			return err
		}
		reply, err := svc.SetArmada(ctx, &fleetgrpc.SetArmadaRequest{Remotes: next})
		if err != nil {
			return err
		}
		a.mu.Lock()
		a.remotes, a.loaded, a.loadErr = reply.GetRemotes(), true, ""
		a.mu.Unlock()
		return nil
	})
	a.publish()
	a.b.svc.agent.sync()
	return err
}

// add tests a remote and registers it.
func (a *armada) add(ctx context.Context, rawURL, token string) (string, error) {
	rawURL, token = strings.TrimSpace(rawURL), strings.TrimSpace(token)
	ssh := fleetclient.IsSSHURL(rawURL)
	switch {
	case rawURL == "":
		return "", errors.New("Enter the remote fleet's gateway URL") //nolint:staticcheck // shown as is
	case a.registered(rawURL):
		return "", errors.New("That remote fleet is already registered") //nolint:staticcheck // shown as is
	case ssh && !sshURLValid(rawURL):
		return "", errors.New("Enter an ssh://[user@]host[:port] URL") //nolint:staticcheck // shown as is
	case !ssh && token == "":
		return "", errors.New("Enter the remote fleet's bearer token") //nolint:staticcheck // shown as is
	}
	if ssh {
		token = ""
	}
	if _, err := a.pingOnce(ctx, rawURL, token); err != nil {
		save := func() {
			if msg, err := a.save(a.b.ctx, rawURL, token); err != nil {
				a.b.Notify("error", "Failed to save remote fleets: %s", toWireError(err).Message)
			} else {
				a.b.Notify("success", "%s", msg)
			}
		}
		if a.b.svc.hostKeys.offer("add", rawURL, err, save) {
			return "", nil // the host key prompt takes over
		}
		return "", fmt.Errorf("Connection test failed: %s", tui.PingErrorText(rawURL, err)) //nolint:staticcheck // shown as is
	}
	return a.save(ctx, rawURL, token)
}

func (a *armada) save(ctx context.Context, rawURL, token string) (string, error) {
	err := a.edit(ctx, func(in []*fleetgrpc.ArmadaRemote) ([]*fleetgrpc.ArmadaRemote, error) {
		for _, r := range in {
			if strings.TrimSpace(r.GetUrl()) == rawURL {
				return nil, errors.New("That remote fleet is already registered") //nolint:staticcheck // shown as is
			}
		}
		return append(in, &fleetgrpc.ArmadaRemote{Url: rawURL, Token: token}), nil
	})
	if err != nil {
		return "", err
	}
	a.setStatus(rawURL, "connected", "")
	msg := "Remote fleet added"
	a.mu.Lock()
	for _, r := range a.remotes {
		if r.GetUrl() == rawURL && r.GetForwardAgent() {
			msg += " — [ agent: on ] from your ssh config (ForwardAgent yes)"
		}
	}
	a.mu.Unlock()
	return msg, nil
}

func (a *armada) remove(ctx context.Context, rawURL string) error {
	return a.edit(ctx, func(in []*fleetgrpc.ArmadaRemote) ([]*fleetgrpc.ArmadaRemote, error) {
		var out []*fleetgrpc.ArmadaRemote
		for _, r := range in {
			if r.GetUrl() != rawURL {
				out = append(out, r)
			}
		}
		return out, nil
	})
}

// setAgent turns ssh-agent forwarding to a remote on or off.
func (a *armada) setAgent(ctx context.Context, rawURL string, on bool) error {
	return a.edit(ctx, func(in []*fleetgrpc.ArmadaRemote) ([]*fleetgrpc.ArmadaRemote, error) {
		for i, r := range in {
			if r.GetUrl() == rawURL {
				in[i] = proto.CloneOf(r)
				in[i].ForwardAgent = on
				return in, nil
			}
		}
		return nil, errors.New("that remote fleet is no longer registered")
	})
}

// order reorders the registry (drag and drop).
func (a *armada) order(ctx context.Context, urls []string) error {
	return a.edit(ctx, func(in []*fleetgrpc.ArmadaRemote) ([]*fleetgrpc.ArmadaRemote, error) {
		byURL := map[string]*fleetgrpc.ArmadaRemote{}
		for _, r := range in {
			byURL[r.GetUrl()] = r
		}
		var out []*fleetgrpc.ArmadaRemote
		for _, u := range urls {
			if r := byURL[u]; r != nil {
				out = append(out, r)
				delete(byURL, u)
			}
		}
		for _, r := range in {
			if byURL[r.GetUrl()] != nil {
				out = append(out, r)
			}
		}
		return out, nil
	})
}

func (a *armada) registered(rawURL string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.remotes {
		if r.GetUrl() == rawURL {
			return true
		}
	}
	return false
}

// agentTarget is the remote this machine's ssh-agent should be served to.
func (a *armada) agentTarget() string {
	key := endpointKey()
	if key == "" {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.remotes {
		if r.GetUrl() == key && r.GetForwardAgent() {
			return key
		}
	}
	return ""
}

// ---- entries -------------------------------------------------------------------

func hostOf(e *armadaEntry) string {
	switch e.Kind {
	case "gateway", "ssh":
		if u, err := url.Parse(e.URL); err == nil && u.Hostname() != "" {
			return strings.ToLower(u.Hostname())
		}
		return e.URL
	case "server":
		if h, _, err := net.SplitHostPort(e.URL); err == nil && h != "" {
			return strings.ToLower(h)
		}
		return strings.ToLower(e.URL)
	}
	return ""
}

// entryName is an entry's short name: its host, told apart from another entry
// on the same host by the gateway session or the ssh authority.
func entryName(e *armadaEntry, sharing int) string {
	name := hostOf(e)
	if name == "" {
		return "local"
	}
	if sharing > 1 {
		u, err := url.Parse(strings.TrimSpace(e.URL))
		switch {
		case err != nil:
		case e.Kind == "gateway":
			seg := strings.Trim(u.Path, "/")
			if i := strings.LastIndex(seg, "/"); i >= 0 {
				seg = seg[i+1:]
			}
			if len(seg) > 8 {
				seg = seg[:8]
			}
			if seg != "" {
				name += " - " + seg
			}
		case e.Kind == "ssh" && u.Hostname() != "":
			name = strings.ToLower(u.Host)
			if u.User != nil && u.User.Username() != "" {
				name = u.User.Username() + "@" + name
			}
		}
	}
	if e.Env {
		name += " (env)"
	}
	return name
}

func (a *armada) entries() []armadaEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	current := endpointKey()
	entries := []armadaEntry{{Kind: "local"}}
	known := map[string]bool{}
	for _, r := range a.remotes {
		kind, badge := "gateway", "gtwy"
		if fleetclient.IsSSHURL(r.GetUrl()) {
			kind, badge = "ssh", "ssh"
		}
		known[r.GetUrl()] = true
		entries = append(entries, armadaEntry{
			Key: r.GetUrl(), Kind: kind, URL: r.GetUrl(), Badge: badge, Registered: true,
			ForwardAgent: r.GetForwardAgent(), token: r.GetToken(),
		})
	}
	for _, e := range a.boot {
		if known[e.Key] {
			continue
		}
		badge := map[string]string{"gateway": "gtwy", "ssh": "ssh", "server": "tcp"}[e.Kind]
		entries = append(entries, armadaEntry{Key: e.Key, Kind: e.Kind, URL: e.URL, Badge: badge, Env: true, token: e.Token})
		known[e.Key] = true
	}
	if cur := currentEndpoint(); cur.Key != "" && !known[cur.Key] {
		badge := map[string]string{"gateway": "gtwy", "ssh": "ssh", "server": "tcp"}[cur.Kind]
		entries = append(entries, armadaEntry{Key: cur.Key, Kind: cur.Kind, URL: cur.URL, Badge: badge, token: cur.Token})
	}
	hosts := map[string]int{}
	for i := range entries {
		hosts[hostOf(&entries[i])]++
	}
	for i := range entries {
		e := &entries[i]
		e.Current = e.Key == current
		e.Name = entryName(e, hosts[hostOf(e)])
		e.Status = a.status[e.URL]
	}
	return entries
}

func (a *armada) publish() {
	entries := a.entries()
	a.mu.Lock()
	loadErr, loaded := a.loadErr, a.loaded
	a.mu.Unlock()
	a.b.Retain("armada", map[string]any{"entries": entries, "loaded": loaded, "error": loadErr})
}

func (a *armada) setStatus(rawURL, state, detail string) {
	a.mu.Lock()
	a.status[rawURL] = remoteStatus{State: state, Detail: detail}
	a.mu.Unlock()
	a.publish()
}

func (a *armada) entry(key string) (armadaEntry, bool) {
	for _, e := range a.entries() {
		if e.Key == key {
			return e, true
		}
	}
	return armadaEntry{}, false
}

// ---- pings ---------------------------------------------------------------------

func (a *armada) pingOnce(ctx context.Context, rawURL, token string) (*fleetgrpc.HelloReply, error) {
	timeout := armadaTimeout
	if fleetclient.IsSSHURL(rawURL) {
		timeout = fleetclient.SSHResolveTimeout + armadaTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return fleetclient.Ping(ctx, rawURL, token)
}

// ping checks one entry and reports whether it answered. It did not when the
// entry is being pinged already, and when an explicit ping raised its unknown
// host key.
func (a *armada) ping(ctx context.Context, e armadaEntry, explicit bool) (answered bool, err error) {
	if e.Kind != "gateway" && e.Kind != "ssh" {
		return false, nil
	}
	a.mu.Lock()
	if a.pinging[e.URL] {
		a.mu.Unlock()
		return false, nil
	}
	a.pinging[e.URL] = true
	a.mu.Unlock()
	a.setStatus(e.URL, "pinging", "")
	_, err = a.pingOnce(ctx, e.URL, e.token)
	a.mu.Lock()
	delete(a.pinging, e.URL)
	a.mu.Unlock()
	if err == nil {
		a.setStatus(e.URL, "connected", "")
		return true, nil
	}
	if fleetclient.UnknownSSHHostKey(err) != nil {
		a.setStatus(e.URL, "error", "unknown host key — select it to review")
		if explicit && a.b.svc.hostKeys.offer("ping", e.URL, err, nil) {
			return false, nil
		}
	} else {
		a.setStatus(e.URL, "error", tui.PingErrorText(e.URL, err))
	}
	return false, errors.New(tui.PingErrorText(e.URL, err))
}

func (a *armada) pingAll() {
	for _, e := range a.entries() {
		go func() { _, _ = a.ping(a.b.ctx, e, false) }()
	}
}

// ---- switch ----------------------------------------------------------------------

// switchTo moves the GUI to another daemon.
func (a *armada) switchTo(key string) (string, error) {
	e, ok := a.entry(key)
	if !ok {
		return "", errors.New("that fleet is not in the armada any more")
	}
	if e.Current {
		a.mu.Lock()
		st := a.status[e.URL].State
		a.mu.Unlock()
		if e.URL != "" && (st == "error" || st == "pinging") {
			a.b.svc.hostKeys.forget(e.URL)
			go func() { _, _ = a.ping(a.b.ctx, e, true) }()
			a.b.link.reconnect()
			return "Retrying " + e.Name + "…", nil
		}
		return "Already connected to " + e.Name, nil
	}
	if e.Kind == "ssh" {
		a.b.svc.hostKeys.forget(e.URL)
	}
	setEndpoint(endpoint{Kind: e.Kind, URL: e.URL, Key: e.Key, Token: e.token})
	a.b.svc.switched()
	a.b.link.rebind()
	a.publish()
	return "Switching to " + e.Name + "…", nil
}

func sshURLValid(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}
