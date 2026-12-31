package devcontainer

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"golang.org/x/sys/unix"
)

func renderNodes() []Accelerator {
	nodes, _ := filepath.Glob("/dev/dri/renderD*")
	var out []Accelerator
	for _, path := range nodes {
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil {
			continue
		}
		id := filepath.Base(path)
		if d, ok := renderDevice(id, st, filepath.Join("/sys/class/drm", id, "device")); ok {
			out = append(out, d)
		}
	}
	return out
}

// Only share real Linux DRM render nodes. Never expose card*, input devices,
// symlinks, or the whole device directory, even when migrating fleet settings.
func renderDevice(id string, st unix.Stat_t, sysDir string) (Accelerator, bool) {
	if fleet.ValidateAccelerator(id) != nil || st.Mode&unix.S_IFMT != unix.S_IFCHR ||
		unix.Major(st.Rdev) != 226 || fmt.Sprintf("renderD%d", unix.Minor(st.Rdev)) != id {
		return Accelerator{}, false
	}
	d := Accelerator{ID: id}
	if st.Mode&0006 != 0006 {
		// A device owned by group root must not confer that group on the
		// entire devcontainer. Only grant the node's non-root group for rw.
		if st.Mode&0060 != 0060 || st.Gid == 0 {
			return Accelerator{}, false
		}
		d.group = strconv.FormatUint(uint64(st.Gid), 10)
	}
	vendor, _ := os.ReadFile(filepath.Join(sysDir, "vendor"))
	label := map[string]string{"0x1002": "AMD", "0x8086": "Intel", "0x10de": "NVIDIA", "0x1af4": "Virtio"}[strings.TrimSpace(string(vendor))]
	if label == "" {
		label = "DRM"
	}
	d.Name = label + " GPU"
	// AMD exposes VRAM here. It helps distinguish an integrated GPU from
	// a discrete one on the same machine without requiring vendor CLIs.
	memory, _ := os.ReadFile(filepath.Join(sysDir, "mem_info_vram_total"))
	if n, err := strconv.ParseUint(strings.TrimSpace(string(memory)), 10, 64); err == nil && n > 0 {
		d.Name += fmt.Sprintf(" · %.2g GiB", float64(n)/(1<<30))
	}
	d.Name += " · " + id
	return d, true
}
