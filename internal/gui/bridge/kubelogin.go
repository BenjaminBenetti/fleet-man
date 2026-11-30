package bridge

import (
	"context"
	"errors"
	"os/exec"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
)

// kubeLoginCommand is the login plugin of the connection in body (a
// KubeCluster as JSON: a saved one or a draft), run on this machine, where it
// is also the daemon's only over the local socket.
func (b *Bridge) kubeLoginCommand(_ context.Context, body string) (*exec.Cmd, error) {
	if fleetclient.IsRemote() {
		return nil, errors.New("the kubeconfig is on the remote daemon's host: log in there")
	}
	c := &fleetgrpc.KubeCluster{}
	if err := unmarshaler.Unmarshal([]byte(body), c); err != nil {
		return nil, err
	}
	return tui.KubeLoginHereCommand(c)
}
