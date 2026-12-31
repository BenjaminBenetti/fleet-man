package devcontainer

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestAcceleratorRenderDevice(t *testing.T) {
	sys := t.TempDir()
	for file, value := range map[string]string{
		"vendor": "0x1002\n", "device": "0x7550\n", "revision": "0xc0\n", "mem_info_vram_total": "17095983104\n",
	} {
		if err := os.WriteFile(filepath.Join(sys, file), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	st := unix.Stat_t{Rdev: unix.Mkdev(226, 128), Mode: unix.S_IFCHR | 0660, Gid: 105}
	d, ok := renderDevice("renderD128", st, sys)
	if !ok || d.group != "105" || d.ID != "renderD128" || d.Name != "AMD Radeon RX 9070 XT · 16 GiB" {
		t.Fatalf("device %+v, %v", d, ok)
	}
	st.Mode |= 0006
	if d, ok = renderDevice("renderD128", st, sys); !ok || d.group != "" {
		t.Fatalf("world-writable render node should not grant extra groups: %+v, %v", d, ok)
	}
	for _, id := range []string{"", "renderD129", "card0", "../../foo"} {
		if _, ok = renderDevice(id, st, sys); ok {
			t.Errorf("accepted %q as renderD128", id)
		}
	}
	for _, bad := range []unix.Stat_t{
		{Rdev: unix.Mkdev(226, 128), Mode: unix.S_IFLNK | 0777},
		{Rdev: unix.Mkdev(226, 128), Mode: unix.S_IFREG | 0666},
		{Rdev: unix.Mkdev(8, 128), Mode: unix.S_IFCHR | 0666},
		{Rdev: unix.Mkdev(226, 128), Mode: unix.S_IFCHR | 0660, Gid: 0},
		{Rdev: unix.Mkdev(226, 128), Mode: unix.S_IFCHR | 0640, Gid: 105},
	} {
		if _, ok = renderDevice("renderD128", bad, sys); ok {
			t.Errorf("accepted unsafe device %+v", bad)
		}
	}
}

func TestAcceleratorWithoutModel(t *testing.T) {
	sys := t.TempDir()
	if err := os.WriteFile(filepath.Join(sys, "mem_info_vram_total"), []byte("137438953472"), 0600); err != nil {
		t.Fatal(err)
	}
	st := unix.Stat_t{Rdev: unix.Mkdev(226, 128), Mode: unix.S_IFCHR | 0666}
	if d, ok := renderDevice("renderD128", st, sys); !ok || d.Name != "DRM GPU · 128 GiB" {
		t.Fatalf("missing model should still show memory in whole GiB: %+v", d)
	}
}

func TestDistinguishRenderNodes(t *testing.T) {
	const model = "AMD Radeon RX 9070 XT · 16 GiB"
	devices := []Accelerator{
		{ID: "renderD128", Name: model, group: "105"},
		{ID: "renderD129", Name: "AMD Radeon 610M · 2 GiB"},
		{ID: "renderD130", Name: model, group: "107"},
	}
	distinguishRenderNodes(devices)
	if devices[0].Name != model+" · renderD128" || devices[2].Name != model+" · renderD130" ||
		devices[1].Name != "AMD Radeon 610M · 2 GiB" {
		t.Fatalf("only identical options need device IDs: %+v", devices)
	}
	auto, _ := selectAccelerator(devices, "auto")
	saved, _ := selectAccelerator(devices, "renderD130")
	if auto.ID != "renderD128" || saved.group != "107" || saved.mapping() != "/dev/dri/renderD130:/dev/dri/renderD130:rw" {
		t.Fatalf("labels changed selection or mapping: %+v, %+v", auto, saved)
	}
}
