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
	ID, Name   string
	State      struct{ Status string }
	Config     struct{ Labels map[string]string }
	HostConfig struct{ AutoRemove bool }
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
	for e := range events {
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
	if !c.owns(&i) || i.State.Status != "created" {
		return nil
	}
	// No force. If Docker already started the process, its lease wins.
	if r, err := d.request(ctx, http.MethodDelete, "/containers/"+i.ID); err == nil {
		r.Body.Close()
	}
	return nil
}
