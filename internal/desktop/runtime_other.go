//go:build !linux

package desktop

import (
	"context"
	"fmt"
	"io"
)

// RunHelper is only invoked in Linux instances.
func RunHelper(_ context.Context, _ []string, _ io.Reader, _, stderr io.Writer) int {
	fmt.Fprintln(stderr, "the desktop helper needs a Linux instance")
	return 1
}
