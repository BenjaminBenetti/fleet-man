package devcontainer

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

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
	distinguishRenderNodes(out)
	return out
}

// Keep Linux device names out of the picker unless two options would
// otherwise look identical. IDs and ordering are independent of the labels.
func distinguishRenderNodes(devices []Accelerator) {
	count := make(map[string]int, len(devices))
	for _, d := range devices {
		count[d.Name]++
	}
	for i, d := range devices {
		if count[d.Name] > 1 {
			devices[i].Name += " · " + d.ID
		}
	}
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
	dev := os.DirFS(sysDir)
	d.Name = gpuModel(dev, os.DirFS("/"))
	if n, err := strconv.ParseUint(gpuField(dev, "mem_info_vram_total"), 10, 64); err == nil && n > 0 {
		if n >= 10<<30 {
			d.Name += fmt.Sprintf(" · %.0f GiB", float64(n)/(1<<30))
		} else {
			d.Name += fmt.Sprintf(" · %.2g GiB", float64(n)/(1<<30))
		}
	}
	return d, true
}
