package appview

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
)

// AutoRemove does not apply between Docker create and start. During
// this short interval a second process owns cleanup if the observer
// dies (including SIGKILL). No journal or engine-wide sweeper is needed.
type creation struct {
	Socket, Name, Token, Network string
	Podman                       bool
}

func (d *dockerAPI) guardCreation(s tapSpec, token string) (func(), error) {
	cmd := exec.Command("/proc/self/exe", "appview", "guard")
	cmd.Env = []string{"GOMAXPROCS=1"}
	w, err := cmd.StdinPipe()
	if err != nil || cmd.Start() != nil {
		return nil, errTap
	}
	enc := json.NewEncoder(w)
	var wg sync.WaitGroup
	finish := make(chan struct{})
	disarm := sync.OnceFunc(func() {
		// The guard itself may have been paused.
		kill := time.AfterFunc(2*time.Second, func() { _ = cmd.Process.Kill() })
		defer kill.Stop()
		close(finish)
		wg.Wait()
		_ = enc.Encode(true)
		w.Close()
		_ = cmd.Wait()
	})
	c := creation{Socket: d.socket, Name: s.name(token), Token: token, Podman: d.libpod != nil}
	if s.alias != "" {
		c.Network = s.mode
	}
	if enc.Encode(c) != nil {
		disarm()
		return nil, errTap
	}
	if c.Network != "" {
		wg.Go(func() {
			ping := time.NewTicker(tap.Lease / 3)
			defer ping.Stop()
			for {
				select {
				case <-finish:
					return
				case <-ping.C:
					if enc.Encode(false) != nil {
						return
					}
				}
			}
		})
	}
	return disarm, nil
}

// GuardCreation watches the handoff to AutoRemove. A receiver also
// holds a Docker network, so keep watching for shutdown if the instance
// observer itself hangs. This process receives no captured data.
func GuardCreation(ctx context.Context, in *os.File) error {
	if err := in.SetReadDeadline(time.Now().Add(tap.Lease)); err != nil {
		return errTap
	}
	var c creation
	dec := bufio.NewScanner(in)
	if !dec.Scan() || json.Unmarshal(dec.Bytes(), &c) != nil || !c.valid() {
		return errTap
	}
	if c.Network != "" {
		monitor, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		wg.Go(func() { c.shutdown(monitor) })
		defer func() { cancel(); wg.Wait() }()
	}
	for {
		var disarm bool
		if !dec.Scan() || json.Unmarshal(dec.Bytes(), &disarm) != nil {
			if c.Podman {
				_ = os.RemoveAll(podmanRoot(c.Token))
			}
			return c.cleanup(ctx)
		}
		if disarm {
			return nil
		}
		if err := in.SetReadDeadline(time.Now().Add(tap.Lease)); err != nil {
			return errTap
		}
	}
}

func (c creation) valid() bool {
	if _, err := hex.DecodeString(c.Token); err != nil || len(c.Token) != 24 {
		return false
	}
	if c.Network == "" {
		return c.Name == tapPrefix+"tap-"+c.Token
	}
	suffix, ok := strings.CutPrefix(c.Name, tapPrefix+"receive-")
	_, err := hex.DecodeString(suffix)
	return len(c.Network) == 64 && dockerID.MatchString(c.Network) && ok && len(suffix) == 24 && err == nil
}

type guardedTap struct {
	ID, Name string
	State    struct {
		Status string
		Paused bool
	}
	Config     struct{ Labels map[string]string }
	HostConfig struct{ AutoRemove bool }
}

func (d *dockerAPI) resumeTap(ctx context.Context, id string, paused bool) bool {
	path := "/kill?signal=CONT"
	if paused {
		path = "/unpause"
	}
	r, err := d.request(ctx, http.MethodPost, "/containers/"+id+path)
	if err != nil {
		return false
	}
	r.Body.Close()
	return true
}

// A paused relay holds both halves of its clients' connections. Docker
// reports a pause even when the observer has also stopped reading.
// Only resume this guard's own disposable process, at most once.
func (c creation) resume(ctx context.Context, d *dockerAPI, e dockerEvent) bool {
	if e.Actor.Attributes[tapLabel] != c.Token {
		return false
	}
	sig := strings.TrimPrefix(e.Actor.Attributes["signal"], "SIG")
	if e.Action != "pause" && !(e.Action == "kill" && (sig == "19" || sig == "STOP")) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	var i guardedTap
	return d.get(ctx, "/containers/"+e.ID+"/json", &i) == nil && i.ID == e.ID && c.owns(&i) &&
		(i.State.Paused || e.Action == "kill" && i.State.Status == "running") && d.resumeTap(ctx, i.ID, i.State.Paused)
}

func (c creation) owns(i *guardedTap) bool {
	return i.Name == "/"+c.Name && i.Config.Labels[tapLabel] == c.Token && i.HostConfig.AutoRemove &&
		len(i.ID) == 64 && dockerID.MatchString(i.ID)
}

// A DNS lookup can detect a replacement but cannot tell when Compose
// starts tearing the project down. Act on the first terminating signal
// even when the observer is frozen. Leave handover to the receiver so
// it can close existing connections before its network is removed.
func (c creation) shutdown(ctx context.Context) {
	d := newDockerAPI(c.Socket)
	defer d.client.CloseIdleConnections()
	if d.ping(ctx) != nil {
		return
	}
	events, stop := (&dockerView{api: d}).subscribe(ctx)
	defer stop()
	if events == nil {
		return
	}
	woke := false
	for e := range events {
		if !woke && c.resume(ctx, d, e) {
			woke = true
		}
		if e.Action != "kill" || e.Actor.Attributes[tapLabel] != "" || reloadSignal(e) {
			continue
		}
		var network struct{ Containers map[string]struct{} }
		if d.get(ctx, "/networks/"+c.Network, &network) != nil {
			continue
		}
		if _, ok := network.Containers[e.ID]; !ok {
			continue
		}
		var i guardedTap
		if d.get(ctx, "/containers/"+c.Name+"/json", &i) != nil || !c.owns(&i) {
			continue
		}
		if d.libpod != nil {
			// Keep Podman's network and DNS cleanup together, as in releaseReceiver.
			d.removeTap(i.ID, c.Token)
			return
		}
		if d.leaveNetwork(ctx, c.Network, i.ID) == nil {
			return
		}
	}
}

func (c creation) cleanup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d := newDockerAPI(c.Socket)
	defer d.client.CloseIdleConnections()
	if err := d.ping(ctx); err != nil {
		return errTap
	}
	var i guardedTap
	// A lost observer can leave a create request in flight.
	for {
		err := d.get(ctx, "/containers/"+url.PathEscape(c.Name)+"/json", &i)
		if !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return errTap
			}
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !c.owns(&i) {
		return nil
	}
	if i.State.Status != "created" {
		if c.Network != "" {
			// A frozen receiver cannot notice EOF or expire its lease.
			// Give a live one time to close its clients before enforcing
			// the independent lease if the observer stopped too.
			select {
			case <-ctx.Done():
			case <-time.After(250 * time.Millisecond):
				d.removeTap(i.ID, c.Token)
			}
		}
		return nil
	}
	// No force. If Docker already started the process, its lease wins.
	if r, err := d.request(ctx, http.MethodDelete, "/containers/"+i.ID); err == nil {
		r.Body.Close()
	}
	return nil
}
