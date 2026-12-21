package fleet

import (
	"math"
	"testing"
)

// TestValidateInstanceMemoryLimitGB checks the bounds the server enforces: a
// value docker would refuse at create time must be refused when it is saved,
// where the user can see which setting is wrong.
func TestValidateInstanceMemoryLimitGB(t *testing.T) {
	for _, gb := range []float64{0, 0.5, 12, MaxInstanceMemoryLimitGB} {
		if err := ValidateInstanceMemoryLimitGB(gb); err != nil {
			t.Errorf("ValidateInstanceMemoryLimitGB(%g) = %v, want accepted", gb, err)
		}
	}
	for _, gb := range []float64{-1, 0.1, MaxInstanceMemoryLimitGB + 1, math.NaN(), math.Inf(1)} {
		if err := ValidateInstanceMemoryLimitGB(gb); err == nil {
			t.Errorf("ValidateInstanceMemoryLimitGB(%g) accepted, want refused", gb)
		}
	}
}

// TestInstanceMemoryDockerSize checks the docker size is whole mebibytes, so a
// fractional limit is kept rather than rounded to a whole GB, and that no
// limit gives no flag at all.
func TestInstanceMemoryDockerSize(t *testing.T) {
	for gb, want := range map[float64]string{0: "", 12: "12288m", 0.5: "512m", 1.25: "1280m"} {
		if got := InstanceMemoryDockerSize(gb); got != want {
			t.Errorf("InstanceMemoryDockerSize(%g) = %q, want %q", gb, got, want)
		}
	}
}

// TestInstanceMemoryBytes checks a Kubernetes instance gets the same cap, to
// the mebibyte, that docker's --memory would give a devcontainer.
func TestInstanceMemoryBytes(t *testing.T) {
	for gb, want := range map[float64]int64{0: 0, 12: 12 << 30, 0.5: 512 << 20, 1.25: 1280 << 20} {
		if got := InstanceMemoryBytes(gb); got != want {
			t.Errorf("InstanceMemoryBytes(%g) = %d, want %d", gb, got, want)
		}
	}
}
