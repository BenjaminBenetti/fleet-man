package tap

import (
	"net/netip"
	"testing"

	"golang.org/x/net/bpf"
)

func TestScopeFilter(t *testing.T) {
	s := Scope{Ports: []uint16{4317, 5318}, Sources: map[netip.Addr]string{
		netip.MustParseAddr("10.0.0.1"):       "api",
		netip.MustParseAddr("10.0.0.2"):       "db",
		netip.MustParseAddr("fd00:abcd:1::2"): "api",
		netip.MustParseAddr("fd00:abcd:1::7"): "db",
	}}
	code, err := filter(s)
	if err != nil {
		t.Fatal(err)
	}
	vm, err := bpf.NewVM(code)
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.5", "fd00:abcd:1::2", "fd00:abcd:2::2", "fd00:abcd:1::7", "fd00:abcd:1::8"} {
		ip := netip.MustParseAddr(addr)
		for _, port := range []uint16{4317, 4318, 5318} {
			b := examplePacket(ip, port, 0, 2, nil)
			n, err := vm.Run(b)
			if err != nil || (n != 0) != (s.Sources[ip] != "" && port != 4318) {
				t.Errorf("%s:%d got %d %v", addr, port, n, err)
			}
			b[9], b[6] = 17, 17
			if n, _ := vm.Run(b); n != 0 {
				t.Error("UDP passed")
			}
		}
	}
}

func TestRingSizes(t *testing.T) {
	normal, idle := Scope{}, Scope{Probing: true}
	if initialBlocks(normal) != 64 || initialBlocks(idle) != 16 {
		t.Fatal("wrong initial buffers")
	}
	// Neither a live ring nor an already grown one should be replaced
	// just because discovery found an exporter or it went away.
	for _, tt := range []struct {
		blocks int
		active bool
		scope  Scope
		drops  bool
		want   int
	}{
		{16, false, idle, false, 16},
		{16, false, normal, false, 64},
		{16, true, normal, false, 16},
		{16, true, idle, true, 64},
		{64, false, normal, false, 64},
		{64, true, normal, true, 128},
		{128, false, idle, false, 128},
		{128, true, normal, true, 256},
		{256, true, normal, true, 256},
	} {
		r := &ring{blocks: tt.blocks, active: tt.active}
		if got := r.targetBlocks(tt.scope, tt.drops); got != tt.want {
			t.Errorf("%+v: got %d blocks", tt, got)
		}
	}
}
