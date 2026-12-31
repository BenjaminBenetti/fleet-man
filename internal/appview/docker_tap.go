package appview

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
)

const tapLabel = "io.fleet.application.tap"

// The reservation name is shared across observers. Docker's atomic create
// admits only one stand-in for the same network and name.
var tapPrefix = "fleet-app-"

type tapSpec struct {
	mode, alias, network string
	scope                tap.Scope
	members              map[string]bool
}

func (s tapSpec) name(token string) string {
	if s.alias != "" {
		sum := sha256.Sum256([]byte(s.mode + "\x00" + s.alias))
		return fmt.Sprintf("%sreceive-%x", tapPrefix, sum[:12])
	}
	return tapPrefix + "tap-" + token
}

var (
	errTap      = errors.New("could not start the telemetry helper")
	errReserved = errors.New("telemetry name already in use")
)

// The engine create API with an empty image is equivalent to FROM scratch
// with --pull never. Nothing is looked up or imported. In particular there
// is no executable selected by a mutable image tag, shell or workspace PATH.
func (s tapSpec) config(token string, userns bool) map[string]any {
	host := map[string]any{
		"NetworkMode": s.mode, "AutoRemove": true, "CapDrop": []string{"ALL"},
		"SecurityOpt": []string{"no-new-privileges"}, "LogConfig": map[string]string{"Type": "none"},
	}
	if userns {
		host["UsernsMode"] = "host"
	}
	cfg := map[string]any{
		"Image": "", "Cmd": []string{"/fleet", "appview", "tap"},
		"OpenStdin": true, "StdinOnce": true, "AttachStdin": true, "AttachStdout": true,
		"Labels": map[string]string{tapLabel: token}, "HostConfig": host,
	}
	if s.alias == "" {
		host["CapAdd"] = []string{"NET_RAW"}
	} else {
		cfg["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{
			s.mode: map[string]any{"Aliases": []string{s.alias}},
		}}
	}
	return cfg
}

func (d *dockerAPI) tapRequest(ctx context.Context, method, path, kind string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+d.prefix+path, body)
	if err != nil {
		return nil, errTap
	}
	if kind == "upgrade" {
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "tcp")
	} else {
		req.Header.Set("Content-Type", kind)
	}
	r, err := d.client.Do(req)
	if err != nil {
		return nil, errTap
	}
	if r.StatusCode == http.StatusSwitchingProtocols || r.StatusCode/100 == 2 {
		return r, nil
	}
	r.Body.Close()
	if r.StatusCode == http.StatusConflict {
		return nil, errReserved
	}
	return nil, errTap
}

// Copy the pinned, already-running Linux executable only. No mount of the
// engine host or user's volumes is needed. The rootfs dies with --rm.
func (d *dockerAPI) stageTap(ctx context.Context, path string) error {
	f, err := os.Open("/proc/self/exe")
	if err != nil {
		return errTap
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return errTap
	}
	var head bytes.Buffer
	t := tar.NewWriter(&head)
	if t.WriteHeader(&tar.Header{Name: "fleet", Size: stat.Size(), Mode: 0555}) != nil {
		return errTap
	}
	// Complete the last 512-byte block, followed by two zero blocks.
	body := io.MultiReader(&head, f, bytes.NewReader(make([]byte, 1024+(-stat.Size()&511))))
	r, err := d.tapRequest(ctx, http.MethodPut, path+"/archive?path=/", "application/x-tar", body)
	if err != nil {
		return errTap
	}
	r.Body.Close()
	return nil
}

// AutoRemove covers exits and a lost parent. Also remove an unstarted or
// frozen helper on cancellation. A container name alone never grants us
// permission to remove it, including when two fleets race for an alias.
func (d *dockerAPI) removeTap(id, token string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := "/containers/" + id
	var i struct {
		ID     string
		Config struct{ Labels map[string]string }
	}
	if d.get(ctx, path+"/json", &i) != nil || i.ID != id || i.Config.Labels[tapLabel] != token {
		return
	}
	if r, err := d.request(ctx, http.MethodDelete, path+"?force=1"); err == nil {
		r.Body.Close()
	}
}

// Attach before starting. The request owns stdin (StdinOnce), so losing
// either end also takes the helper down without another API request.
func (d *dockerAPI) runTap(ctx context.Context, s tapSpec, userns bool, changes <-chan tap.Scope, emit func(tap.Record)) error {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return errTap
	}
	token := fmt.Sprintf("%x", b)
	body, err := json.Marshal(s.config(token, userns))
	if err != nil {
		return errTap
	}
	// Finish the create handshake even on cancellation to learn the id
	// of the disposable rootfs that we must clean up.
	create, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	r, err := d.tapRequest(create, http.MethodPost, "/containers/create?name="+url.QueryEscape(s.name(token)), "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	var made struct{ ID string }
	err = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&made)
	r.Body.Close()
	stop()
	if err != nil || len(made.ID) != 64 || !dockerID.MatchString(made.ID) {
		return errTap
	}
	defer d.removeTap(made.ID, token)
	path := "/containers/" + made.ID
	start, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := d.stageTap(start, path); err != nil {
		return err
	}
	r, err = d.tapRequest(ctx, http.MethodPost, path+"/attach?stream=1&stdin=1&stdout=1", "upgrade", nil)
	if err != nil {
		return errTap
	}
	defer r.Body.Close()
	pipe, ok := r.Body.(io.ReadWriteCloser)
	if !ok || r.StatusCode != http.StatusSwitchingProtocols {
		return errTap
	}
	closed := make(chan struct{})
	closePipe := context.AfterFunc(ctx, func() {
		defer close(closed)
		_ = pipe.Close()
		// A client may cache the stand-in address for tens of seconds.
		// Release it at create, ahead of Docker's slower process cleanup,
		// so the new collector can take the same address on start.
		if s.alias != "" {
			d.leaveNetwork(s.mode, made.ID)
		}
	})
	defer func() {
		if !closePipe() {
			<-closed
		}
	}()
	r, err = d.request(start, http.MethodPost, path+"/start")
	if err != nil {
		return errTap
	}
	r.Body.Close()
	cancel()
	return streamTap(ctx, pipe, s, changes, emit)
}

// Docker's non-TTY attach stream prefixes each write with an 8-byte
// multiplex header. Stderr is never requested, forwarded or logged.
type dockerStdout struct {
	r    io.Reader
	left uint32
}

func (r *dockerStdout) Read(p []byte) (int, error) {
	for r.left == 0 {
		var h [8]byte
		if _, err := io.ReadFull(r.r, h[:]); err != nil {
			return 0, err
		}
		if h[0] != 1 || h[1]|h[2]|h[3] != 0 {
			return 0, errTap
		}
		r.left = binary.BigEndian.Uint32(h[4:])
	}
	n, err := r.r.Read(p[:min(len(p), int(r.left))])
	r.left -= uint32(n)
	return n, err
}

func streamTap(ctx context.Context, pipe io.ReadWriteCloser, s tapSpec, changes <-chan tap.Scope, emit func(tap.Record)) error {
	commands := json.NewEncoder(pipe)
	if err := commands.Encode(tap.Control{Scope: &s.scope, Alias: s.alias}); err != nil {
		return errTap
	}
	counter := tap.NewCounter(&dockerStdout{r: bufio.NewReaderSize(pipe, 32<<10)})
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer pipe.Close()
		tick := time.NewTicker(tap.Lease / 3)
		defer tick.Stop()
		for {
			var cmd tap.Control
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				cmd.Ping = true
			case cmd.Ack = <-counter.Acks:
			case next := <-changes:
				cmd.Scope = &next
			}
			if commands.Encode(cmd) != nil {
				return
			}
		}
	}()
	defer func() { cancel(); _ = pipe.Close(); <-done }()
	for {
		record, err := tap.Read(counter)
		if err != nil {
			return err
		}
		emit(*record)
	}
}

func (d *dockerAPI) leaveNetwork(network, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"Container": id, "Force": true})
	if r, err := d.tapRequest(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/disconnect", "application/json", bytes.NewReader(body)); err == nil {
		r.Body.Close()
	}
}
