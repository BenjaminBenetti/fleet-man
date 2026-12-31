package devcontainer

import (
	"testing"
	"testing/fstest"
)

func TestGPUModel(t *testing.T) {
	for _, tc := range []struct {
		vendor, device, revision, product, want string
	}{
		{"0x1002", "0x7550", "0xc0", "", "AMD Radeon RX 9070 XT"},
		{"0X1002", "0X7550", "0XC2", "", "AMD Radeon RX 9070 GRE"},
		{"1002", "7550", "c3", "", "AMD Radeon RX 9070"},
		{"1002", "7550", "c0", "AMD Radeon Graphics", "AMD Radeon RX 9070 XT"},
		{"1002", "7550", "", "", "AMD Radeon RX 9070/9070 XT/9070 GRE"},
		{"1002", "7550", "zzz", "", "AMD Radeon RX 9070/9070 XT/9070 GRE"},
		{"1002", "13c0", "c9", "", "AMD Radeon 610M"},
		{"1002", "73bf", "c1", "", "AMD Radeon RX 6800 XT"},
		{"1002", "6808", "00", "", "AMD FirePro W7000"}, // First of two names with this ID in libdrm.
		{"8086", "e20b", "", "", "Intel Arc B580"},
		{"8086", "9a49", "", "N/A", "Intel Iris Xe Graphics"},
		{"8086", "ffff", "", "Intel(R) Arc A750", "Intel(R) Arc A750"},
		{"8086", "e20b", "", "Bad UTF-8\xff", "Intel Arc B580"},
		{"10de", "2684", "", "", "NVIDIA GeForce RTX 4090"},
		{"10de", "ffff", "", "NVIDIA Workstation GPU\n", "NVIDIA Workstation GPU"},
		{"1002", "ffff", "", "Radeon Pro", "AMD Radeon Pro"},
		{"1002", "ffff", "", "unknown", "AMD GPU"},
		{"8086", "ffff", "", "GPU\nsecond line", "Intel GPU"},
		{"10de", "ffff", "", "GPU\x1b[0m", "NVIDIA GPU"},
		{"1af4", "", "", "", "Virtio GPU"},
		{"", "", "", "", "DRM GPU"},
	} {
		dev := fstest.MapFS{
			"vendor": {Data: []byte(tc.vendor)}, "device": {Data: []byte(tc.device)},
			"revision": {Data: []byte(tc.revision)}, "product_name": {Data: []byte(tc.product)},
		}
		if got := gpuModel(dev, fstest.MapFS{}); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}

func TestGPUModelNewerAMDRevision(t *testing.T) {
	host := fstest.MapFS{
		"usr/share/libdrm/amdgpu.ids": {Data: []byte("# header\n1.0.0\n7550, zz, Invalid\n7550, 4, Different revision\n7550,\tA,\tAMD New Radeon\n")},
	}
	dev := fstest.MapFS{
		"vendor": {Data: []byte("0x1002")}, "device": {Data: []byte("0x7550")}, "revision": {Data: []byte("0x0a")},
	}
	if got := gpuModel(dev, host); got != "AMD New Radeon" {
		t.Errorf("new device revision: %q", got)
	}
}

func TestGPUModelNVIDIADriver(t *testing.T) {
	const dir = "proc/driver/nvidia/gpus/"
	host := fstest.MapFS{
		dir + "0000:03:00.0/information": {Data: []byte("Model:   GeForce RTX 5090\nBus Location: 0000:03:00.0\n")},
	}
	if got := singleNVIDIAModel(host); got != "NVIDIA GeForce RTX 5090" {
		t.Fatalf("single runtime GPU: %q", got)
	}
	host[dir+"0000:06:00.0/information"] = &fstest.MapFile{Data: []byte("Model:\tNVIDIA RTX A6000\n")}
	if got := singleNVIDIAModel(host); got != "" {
		t.Errorf("Docker could assign either card, got %q", got)
	}
	dev := fstest.MapFS{
		"vendor": {Data: []byte("0x10de")}, "uevent": {Data: []byte("DRIVER=nvidia\nPCI_SLOT_NAME=0000:06:00.0\n")},
	}
	if got := gpuModel(dev, host); got != "NVIDIA RTX A6000" {
		t.Errorf("model for selected PCI slot: %q", got)
	}
}
