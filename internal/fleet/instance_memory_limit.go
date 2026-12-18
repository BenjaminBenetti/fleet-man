package fleet

import (
	"fmt"
	"math"
	"strconv"
)

// MaxInstanceMemoryLimitGB is the largest per-instance memory limit a fleet
// takes, the same ceiling as a workflow's (MaxWorkflowMemoryLimitGB).
const MaxInstanceMemoryLimitGB = MaxWorkflowMemoryLimitGB

// MinInstanceMemoryLimitGB is the smallest non-zero limit. Docker refuses
// anything under 6 MB, and a devcontainer cannot finish its own setup in
// much less than half a gigabyte, so a smaller value is a typo, not a choice.
const MinInstanceMemoryLimitGB = 0.5

// ValidateInstanceMemoryLimitGB accepts 0 (no limit) or a number of GB from
// MinInstanceMemoryLimitGB to MaxInstanceMemoryLimitGB, and refuses anything
// else, NaN included.
func ValidateInstanceMemoryLimitGB(gb float64) error {
	if gb == 0 {
		return nil
	}
	if math.IsNaN(gb) || gb < MinInstanceMemoryLimitGB || gb > MaxInstanceMemoryLimitGB {
		return fmt.Errorf("instance memory limit must be 0 (no limit) or from %g to %d GB", MinInstanceMemoryLimitGB, MaxInstanceMemoryLimitGB)
	}
	return nil
}

// InstanceMemoryDockerSize renders a limit in GB as a docker size in whole
// mebibytes ("12288m" for 12), the unit docker's --memory takes without
// rounding a fractional GB away. It returns "" for 0: no limit, no flag.
func InstanceMemoryDockerSize(gb float64) string {
	if gb <= 0 {
		return ""
	}
	return strconv.FormatInt(int64(math.Round(gb*1024)), 10) + "m"
}
