package bridge

import (
	"os"
	"sync"

	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
)

// endpoint is a fleet daemon the GUI can be on.
type endpoint struct {
	Kind  string `json:"kind"` // local | gateway | ssh | server
	URL   string `json:"url,omitempty"`
	Key   string `json:"key"`
	Token string `json:"-"`
}

// The environment variables are the switch, as in the TUI: every dial
// re-reads them and the commands the GUI runs inherit them. endpointMu keeps a
// switch from being read half-way.
var endpointMu sync.RWMutex

func currentEndpoint() endpoint {
	endpointMu.RLock()
	defer endpointMu.RUnlock()
	if v := os.Getenv(fleetclient.EnvGateway); v != "" {
		return endpoint{Kind: "gateway", URL: v, Key: v, Token: os.Getenv(fleetclient.EnvToken)}
	}
	if v := os.Getenv(fleetclient.EnvSSH); v != "" {
		return endpoint{Kind: "ssh", URL: v, Key: v}
	}
	if v := os.Getenv(fleetclient.EnvServer); v != "" {
		return endpoint{Kind: "server", URL: v, Key: "server:" + v}
	}
	return endpoint{Kind: "local"}
}

// endpointKey identifies the current endpoint; "" is the local daemon.
func endpointKey() string { return currentEndpoint().Key }

// setEndpoint makes e the endpoint every later dial goes to.
func setEndpoint(e endpoint) {
	endpointMu.Lock()
	defer endpointMu.Unlock()
	for _, name := range []string{fleetclient.EnvGateway, fleetclient.EnvSSH, fleetclient.EnvServer, fleetclient.EnvToken} {
		_ = os.Unsetenv(name)
	}
	switch e.Kind {
	case "gateway":
		_ = os.Setenv(fleetclient.EnvGateway, e.URL)
		_ = os.Setenv(fleetclient.EnvToken, e.Token)
	case "ssh":
		_ = os.Setenv(fleetclient.EnvSSH, e.URL)
	case "server":
		_ = os.Setenv(fleetclient.EnvServer, e.URL)
	}
	if e.Kind == "local" {
		_ = os.Unsetenv(fleetclient.EnvTUIProvidesAgent)
	} else {
		_ = os.Setenv(fleetclient.EnvTUIProvidesAgent, "1")
	}
}
