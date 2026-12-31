//go:build !nok8s

package gui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
)

func TestDesktopTarget(t *testing.T) {
	const id = "0abcdef1234567890abcdef123456789"
	const target = "web/dev/" + id
	for _, env := range []string{fleetclient.EnvServer, fleetclient.EnvSSH, fleetclient.EnvGateway} {
		t.Setenv(env, "")
	}
	if got, err := parseDesktopTarget(""); err != nil || got != nil {
		t.Fatalf("normal launch: %#v %v", got, err)
	}
	for _, invalid := range []string{"/dev/" + id, "web/x/y/" + id, "web/../" + id, "web/dev/abc", "web/dev/" + strings.ToUpper(id)} {
		if _, err := parseDesktopTarget(invalid); err == nil {
			t.Errorf("accepted invalid target %q", invalid)
		}
	}
	t.Setenv(fleetclient.EnvToken, "private-test-token")
	for _, test := range []struct{ env, address, kind string }{
		{"", "", "local"},
		{fleetclient.EnvServer, "example:1234", "server"},
		{fleetclient.EnvSSH, "ssh://test@example", "ssh"},
		{fleetclient.EnvGateway, "https://example.test", "gateway"},
	} {
		if test.env != "" {
			t.Setenv(test.env, test.address)
		}
		got, err := parseDesktopTarget(target)
		if err != nil || got == nil || *got != (desktopTarget{Fleet: "web", Instance: "dev", ID: id, Kind: test.kind, URL: test.address}) {
			t.Fatalf("%s target: %#v %v", test.kind, got, err)
		}
		if raw, err := json.Marshal(got); err != nil || strings.Contains(string(raw), "private-test-token") {
			t.Errorf("unexpected desktop payload %s: %v", raw, err)
		}
	}
}
