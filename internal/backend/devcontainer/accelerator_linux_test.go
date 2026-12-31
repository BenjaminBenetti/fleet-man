package devcontainer

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestAcceleratorRenderDevice(t *testing.T) {
	sys := t.TempDir()
	for file, value := range map[string]string{"vendor": "0x1002\n", "mem_info_vram_total": "17095983104\n"} {
		if err := os.WriteFile(filepath.Join(sys, file), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	st := unix.Stat_t{Rdev: unix.Mkdev(226, 128), Mode: unix.S_IFCHR | 0660, Gid: 105}
	d, ok := renderDevice("renderD128", st, sys)
	if !ok || d.group != "105" || d.Name != "AMD GPU · 16 GiB · renderD128" {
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
