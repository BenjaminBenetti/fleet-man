package fleet

import (
	"fmt"
	"strconv"
	"strings"
)

// ValidateAccelerator accepts configuration even if the daemon cannot see the
// device right now. Provisioning resolves the choice again against actual GPU
// devices. Clients cannot supply arbitrary paths or Docker run arguments.
func ValidateAccelerator(id string) error {
	switch id {
	case "", "auto", "nvidia":
		return nil
	}
	if n, err := strconv.ParseUint(strings.TrimPrefix(id, "renderD"), 10, 32); err == nil && n >= 128 && id == fmt.Sprintf("renderD%d", n) {
		return nil
	}
	return fmt.Errorf("invalid accelerator %q: use auto, nvidia, a render device ID, or empty to turn off", id)
}
