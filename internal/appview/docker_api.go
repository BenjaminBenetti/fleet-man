package appview

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Follow the CLI's selected Docker endpoint, but never contact a remote
// engine or silently fall through to another engine when one is selected.
func dockerSocket() string {
	socket, _, _ := dockerEndpoint()
	return socket
}

// selected also distinguishes an explicit, unavailable connection from
// the absence of an API socket on a daemonless Podman installation.
// A nonempty shellSocket tells the client which local fallback to use.
// Paths from the user's environment stay inside the instance.
func dockerEndpoint() (socket string, selected bool, shellSocket string) {
	dir := os.Getenv("DOCKER_CONFIG")
	home, _ := os.UserHomeDir()
	if dir == "" {
		dir = filepath.Join(home, ".docker")
	}
	name := os.Getenv("DOCKER_CONTEXT")
	host := os.Getenv("DOCKER_HOST")
	if name == "" && host == "" {
		var config struct{ CurrentContext string }
		if readDockerConfig(filepath.Join(dir, "config.json"), &config) {
			name = config.CurrentContext
		}
	}
	if name != "" && name != "default" {
		var meta struct {
			Endpoints map[string]struct{ Host string }
		}
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
		if !readDockerConfig(filepath.Join(dir, "contexts", "meta", key, "meta.json"), &meta) {
			return "", true, ""
		}
		host = meta.Endpoints["docker"].Host
		if host == "" {
			return "", true, ""
		}
	}
	if name == "" && host == "" {
		host = os.Getenv("CONTAINER_HOST")
		if host != "" {
			// Docker's CLI ignores Podman's endpoint selection.
			shellSocket = "container-host"
		} else if os.Getenv("CONTAINER_CONNECTION") != "" {
			return "", true, ""
		}
	}
	if host != "" {
		sock, ok := strings.CutPrefix(host, "unix://")
		if !ok || !filepath.IsAbs(sock) {
			return "", true, ""
		}
		return sock, true, shellSocket
	}
	runtime := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(runtime) {
		runtime = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	}
	for _, candidate := range localSockets(home, runtime) {
		if info, err := os.Stat(candidate.path); errors.Is(err, os.ErrPermission) || err == nil && info.Mode()&os.ModeSocket != 0 {
			return candidate.path, false, candidate.kind
		}
	}
	return "", name != "", ""
}

type localSocket struct{ path, kind string }

func localSockets(home, runtime string) []localSocket {
	paths := []localSocket{
		{"/var/run/docker.sock", ""},
		{"/var/run/docker-host.sock", "host"},
		{filepath.Join(runtime, "docker.sock"), "runtime"},
		{filepath.Join(runtime, "podman/podman.sock"), "runtime-podman"},
	}
	if filepath.IsAbs(home) {
		paths = append(paths, localSocket{filepath.Join(home, ".docker/run/docker.sock"), "home"})
	}
	// A system Podman socket belongs to a different store from the
	// session user's, and even its parent may be private to root.
	return append(paths, localSocket{"/run/podman/podman.sock", "podman"})
}

func readDockerConfig(path string, v any) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(v) == nil
}

type dockerAPI struct {
	local, localOnly atomic.Bool

	client *http.Client
	prefix string
	socket string
	libpod *dockerAPI
}

var errDockerDenied = errors.New("Docker denied the request")

func newDockerAPI(socket string) *dockerAPI {
	d := &dockerAPI{socket: socket}
	d.client = &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
				if err != nil {
					return nil, err
				}
				local := localEnginePeer(c)
				if !local && d.localOnly.Load() {
					c.Close()
					return nil, errDockerScope
				}
				d.local.Store(local)
				return c, nil
			},
			IdleConnTimeout:       15 * time.Second,
			MaxIdleConnsPerHost:   8,
			ResponseHeaderTimeout: 30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return d
}

func (d *dockerAPI) request(ctx context.Context, method, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+d.prefix+path, nil)
	if err != nil {
		return nil, err
	}
	r, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	if r.StatusCode/100 == 2 || method == http.MethodPost && r.StatusCode == http.StatusNotModified {
		return r, nil
	}
	// A Docker error body can contain arguments, paths and secrets.
	r.Body.Close()
	switch r.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		// We opened the socket. A policy refusal is not a reason to
		// retry as another user.
		return nil, errDockerDenied
	case http.StatusNotFound:
		return nil, os.ErrNotExist
	default:
		return nil, errors.New("Docker request failed")
	}
}

func (d *dockerAPI) get(ctx context.Context, path string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := d.request(ctx, http.MethodGet, path)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(v)
}

func (d *dockerAPI) ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, err := d.request(ctx, http.MethodGet, "/_ping")
	if err != nil {
		return err
	}
	r.Body.Close()
	if v := r.Header.Get("Libpod-API-Version"); podmanVersion.MatchString(v) {
		d.libpod = &dockerAPI{client: d.client, prefix: "/v" + v + "/libpod", socket: d.socket}
	}
	if v := r.Header.Get("API-Version"); strings.HasPrefix(v, "1.") {
		if _, err := strconv.ParseUint(v[2:], 10, 16); err == nil {
			d.prefix = "/v" + v
		}
	}
	return nil
}

// The event stream may lag a network change, rename or restart. Resolve the
// full id again before using it (Docker also accepts a name in its place).
// Capture only the generation, never the inspection's environment or argv.
func (d *dockerAPI) target(scope dockerScope, source *dockerInspect, stop *atomic.Bool) target {
	id, tty, pid := source.ID, source.Config.Tty, source.State.PID
	status, started := source.State.Status, source.State.StartedAt
	path := "/containers/" + id + "/"
	current := func(ctx context.Context, action bool) (*dockerInspect, dockerScope) {
		now := scope
		if scope.shared {
			var me dockerInspect
			if d.get(ctx, "/containers/"+scope.self+"/json", &me) != nil || me.ID != scope.self {
				return nil, scope
			}
			now.setSelf(&me)
			// Inspect includes arguments and environment. Verify membership
			// using just a fresh list before requesting any of those fields.
			var all []dockerSummary
			filter := map[string][]string{}
			if now.host || !filepath.IsAbs(now.workspace) {
				filter["id"] = []string{id}
				if owner := now.networkOwner; owner != "" && owner != id {
					filter["id"] = append(filter["id"], owner)
				}
			}
			if d.get(ctx, "/containers/json?all=1&filters="+dockerFilters(filter), &all) != nil {
				return nil, now
			}
			now.checkWorkspace(all)
			now.networks = now.instanceNetworks(all, now.networks)
			if !slices.ContainsFunc(all, func(c dockerSummary) bool {
				return c.ID == id && now.includes(c) && !c.hidden() && c.Labels[tapLabel] == ""
			}) {
				return nil, now
			}
		}
		var i dockerInspect
		if d.get(ctx, path+"json", &i) != nil || i.ID != id || action && (i.State.Status != status || !i.State.StartedAt.Equal(started)) {
			return nil, scope
		}
		if !scope.shared {
			return &i, scope
		}
		c := dockerSummary{dockerMeta: i.dockerMeta, Names: []string{i.Name}, Labels: i.Config.Labels, State: i.State.Status, Image: i.Config.Image}
		if !now.includes(c) || c.hidden() {
			return nil, now
		}
		return &i, now
	}
	return target{
		Forward: func(ctx context.Context, port uint32, ready func(uint32)) error {
			address := func() string {
				i, now := current(ctx, true)
				if i == nil || i.State.PID != pid {
					return ""
				}
				var ports fleetgrpc.AppNode
				i.ports(&ports, now)
				if !slices.Contains(ports.Forwardable, port) {
					return ""
				}
				return net.JoinHostPort(i.forwardHost(now), strconv.Itoa(int(port)))
			}
			if scope.host {
				addr := address()
				if addr == "" || scope.forwardSibling == nil {
					return errors.New("the sibling or port changed")
				}
				return scope.forwardSibling(ctx, addr, ready)
			}
			if scope.rootless {
				c := container{ID: id, PID: pid}
				return c.forwardRootless(ctx, scope.nsenter, address, ready)
			}
			return forwardDocker(ctx, address, ready)
		},
		Action: func(ctx context.Context, action string) error {
			switch action {
			case "start", "stop", "restart":
			default:
				return errors.New("unsupported container action")
			}
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if i, _ := current(ctx, true); i == nil {
				return errors.New("the container changed or is no longer available")
			}
			// The die event can precede the HTTP response.
			if action == "stop" {
				stop.Store(true)
			}
			r, err := d.request(ctx, http.MethodPost, path+action)
			if action == "stop" && (err != nil || r.StatusCode == http.StatusNotModified) {
				stop.Store(false)
			}
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return errors.New("the container no longer exists")
				}
				return fmt.Errorf("Docker could not %s the container", action)
			}
			r.Body.Close()
			return nil
		},
		Logs: func(ctx context.Context, tail uint32, follow bool, emit func(*fleetgrpc.AppLogLine)) error {
			i, _ := current(ctx, false)
			if i == nil {
				return errors.New("the container is no longer available")
			}
			q := url.Values{
				"stdout": {"true"}, "stderr": {"true"}, "timestamps": {"true"},
				"follow": {strconv.FormatBool(follow)}, "tail": {strconv.FormatUint(uint64(tail), 10)},
			}
			r, err := d.request(ctx, http.MethodGet, path+"logs?"+q.Encode())
			if err != nil {
				return errors.New("Docker could not read the container logs")
			}
			defer r.Body.Close()
			err = readLogStream(ctx, r.Body, logSource{multiplex: !tty, started: i.State.StartedAt}, emit)
			if err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
				return errors.New("the container log stream ended unexpectedly")
			}
			return ctx.Err()
		},
	}
}
