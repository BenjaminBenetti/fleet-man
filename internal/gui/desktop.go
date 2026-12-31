//go:build !nok8s

package gui

import (
	"context"
	"errors"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
)

// desktopTarget travels to the window over the authenticated GUI ask channel.
// Include the endpoint, never its token. An existing GUI may be on a different
// Armada member with fleets and instances of exactly the same name.
type desktopTarget struct {
	Fleet    string `json:"fleet"`
	Instance string `json:"instance"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	URL      string `json:"url"`
}

func parseDesktopTarget(value string) (*desktopTarget, error) {
	if value == "" {
		return nil, nil
	}
	parts := strings.Split(value, "/")
	if len(parts) != 3 || fleet.ValidateFleetName(parts[0]) != nil || fleet.ValidateInstanceName(parts[1]) != nil || !desktop.ValidID(parts[2]) {
		return nil, errors.New("--desktop needs fleet/instance/session-id")
	}
	t := &desktopTarget{Fleet: parts[0], Instance: parts[1], ID: parts[2], Kind: "local"}
	if r, ok := fleetclient.CurrentRemote(); ok {
		t.Kind, t.URL = string(r.Kind), r.Address
	}
	return t, nil
}

func (t *desktopTarget) open(ctx context.Context) error {
	if t == nil {
		return nil
	}
	return Ask(ctx, "desktop.open", t, nil)
}
