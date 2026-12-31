package appview

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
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
type creation struct{ Socket, Name, Token string }

func (d *dockerAPI) guardCreation(name, token string) (func(), error) {
	cmd := exec.Command("/proc/self/exe", "appview", "guard")
	cmd.Env = []string{"GOMAXPROCS=1"}
	w, err := cmd.StdinPipe()
	if err != nil || cmd.Start() != nil {
		return nil, errTap
	}
	enc := json.NewEncoder(w)
	disarm := sync.OnceFunc(func() {
		_ = enc.Encode(true)
		w.Close()
		_ = cmd.Wait()
	})
	if enc.Encode(creation{d.socket, name, token}) != nil {
		disarm()
		return nil, errTap
	}
	return disarm, nil
}

// GuardCreation is the other end of guardCreation. A complete handshake
// needs no Docker call. EOF or expiry before handoff checks just the one
// name preselected by this observer.
func GuardCreation(ctx context.Context, in *os.File) error {
	if err := in.SetReadDeadline(time.Now().Add(tap.Lease)); err != nil {
		return errTap
	}
	var c creation
	var done bool
	dec := json.NewDecoder(io.LimitReader(in, 2048))
	if dec.Decode(&c) != nil {
		return errTap
	}
	if dec.Decode(&done) == nil && done {
		return nil
	}
	return c.cleanup(ctx)
}

func (c creation) cleanup(ctx context.Context) error {
	valid := func(s string) bool {
		_, err := hex.DecodeString(s)
		return err == nil && len(s) == 24
	}
	key, receiver := strings.CutPrefix(c.Name, tapPrefix+"receive-")
	if !valid(c.Token) || c.Name != tapPrefix+"tap-"+c.Token && !(receiver && valid(key)) {
		return errTap
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d := newDockerAPI(c.Socket)
	defer d.client.CloseIdleConnections()
	if err := d.ping(ctx); err != nil {
		return errTap
	}
	var i struct {
		ID, Name   string
		State      struct{ Status string }
		Config     struct{ Labels map[string]string }
		HostConfig struct{ AutoRemove bool }
	}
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
	if i.Name != "/"+c.Name || i.Config.Labels[tapLabel] != c.Token || !i.HostConfig.AutoRemove ||
		i.State.Status != "created" || len(i.ID) != 64 || !dockerID.MatchString(i.ID) {
		return nil
	}
	// No force. If Docker already started the process, its lease wins.
	if r, err := d.request(ctx, http.MethodDelete, "/containers/"+i.ID); err == nil {
		r.Body.Close()
	}
	return nil
}
