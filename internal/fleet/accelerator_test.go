package fleet

import "testing"

func TestValidateAccelerator(t *testing.T) {
	for _, id := range []string{"", "auto", "nvidia", "renderD128", "renderD205"} {
		if err := ValidateAccelerator(id); err != nil {
			t.Errorf("ValidateAccelerator(%q): %v", id, err)
		}
	}
	for _, id := range []string{
		"Auto", " auto", "--privileged", "128", "/dev/dri/renderD128", "card0",
		"renderD", "renderD127", "renderD0128", "renderD+128", "renderD128\n",
		"renderD128:/dev/foo", "renderD129/..", "renderD18446744073709551616",
	} {
		if ValidateAccelerator(id) == nil {
			t.Errorf("accepted invalid accelerator %q", id)
		}
	}
}
