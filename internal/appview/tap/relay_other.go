//go:build !linux

package tap

import (
	"context"
	"net/netip"
)

func (relayListeners) bind(context.Context, []netip.Addr, []uint16) {}
