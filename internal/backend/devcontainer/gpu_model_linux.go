package devcontainer

import (
	_ "embed"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Fleet runs on minimal hosts too. Keep the names available without lspci,
// a graphics stack, network access or a database to load at daemon startup.
// Each line is vendor:device[:revision] followed by a space and the name.
//
//go:embed gpuids/models.txt
var gpuModels string

func gpuLookup(key string) string {
	_, rest, _ := strings.Cut(gpuModels, "\n"+key+" ")
	name, _, _ := strings.Cut(rest, "\n")
	return name
}

func gpuField(dir fs.FS, path string) string {
	data, _ := fs.ReadFile(dir, path)
	return strings.TrimSpace(string(data))
}

func pciField(dev fs.FS, field string, bits int) string {
	s := strings.TrimPrefix(strings.ToLower(gpuField(dev, field)), "0x")
	n, err := strconv.ParseUint(s, 16, bits)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%0*x", bits/4, n)
}

func gpuModel(dev, host fs.FS) string {
	vendor, device := pciField(dev, "vendor", 16), pciField(dev, "device", 16)
	brand := map[string]string{"1002": "AMD", "8086": "Intel", "10de": "NVIDIA", "1af4": "Virtio"}[vendor]
	key := vendor + ":" + device
	name := cleanGPUName(gpuField(dev, "product_name"))
	if name == "" && vendor == "10de" {
		// NVIDIA exposes the driver-reported name by PCI slot. DRM card
		// numbers and the driver's GPU indices need not have the same order.
		if slot := gpuLine(gpuField(dev, "uevent"), "PCI_SLOT_NAME="); slot != "" && !strings.Contains(slot, "/") {
			name = nvidiaModel(host, "proc/driver/nvidia/gpus/"+slot+"/information")
		}
	}
	if name == "" && vendor == "1002" && device != "" {
		if rev := pciField(dev, "revision", 8); rev != "" {
			name = gpuLookup(key + ":" + rev)
			if name == "" {
				// A newer libdrm on the host may know a new revision.
				name = amdModel(gpuField(host, "usr/share/libdrm/amdgpu.ids"), device, rev)
			}
		}
	}
	if name == "" {
		name = gpuLookup(key)
	}
	if name == "" {
		if brand == "" {
			return "DRM GPU"
		}
		return brand + " GPU"
	}
	if brand == "" || strings.HasPrefix(name, brand+" ") || strings.HasPrefix(name, brand+"(") || strings.HasPrefix(name, "ATI ") {
		return name
	}
	return brand + " " + name
}

// Keep driver strings on a single line in the GUI, terminal and job log.
func cleanGPUName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) > 160 || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return ""
	}
	switch strings.ToLower(name) {
	case "unknown", "n/a", "none", "(null)", "gpu", "amd radeon graphics", "amd radeon(tm) graphics":
		return ""
	}
	return name
}

func gpuLine(data, prefix string) string {
	for line := range strings.Lines(data) {
		if s, ok := strings.CutPrefix(line, prefix); ok {
			return cleanGPUName(s)
		}
	}
	return ""
}

func amdModel(ids, device, revision string) string {
	for line := range strings.Lines(ids) {
		id, rest, _ := strings.Cut(line, ",")
		if !strings.EqualFold(strings.TrimSpace(id), device) {
			continue
		}
		rev, model, _ := strings.Cut(rest, ",")
		n, err := strconv.ParseUint(strings.TrimSpace(rev), 16, 8)
		if err == nil && fmt.Sprintf("%02x", n) == revision {
			return cleanGPUName(model)
		}
	}
	return ""
}

func nvidiaModel(host fs.FS, file string) string {
	name := gpuLine(gpuField(host, file), "Model:")
	if name != "" && !strings.HasPrefix(name, "NVIDIA ") {
		return "NVIDIA " + name
	}
	return name
}

func localNVIDIAModel() string {
	return singleNVIDIAModel(os.DirFS("/"))
}

// Docker --gpus=1 does not select a particular card on a multi-GPU host.
func singleNVIDIAModel(host fs.FS) string {
	slots, _ := fs.Glob(host, "proc/driver/nvidia/gpus/*")
	if len(slots) != 1 {
		return ""
	}
	return nvidiaModel(host, slots[0]+"/information")
}
