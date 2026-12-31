//go:build !linux

package tap

import (
	"context"
	"errors"
)

func sniff(context.Context, *capture, <-chan Scope, func()) error {
	return errors.New("packet capture needs Linux")
}
