package bridge

import "testing"

func TestBrowserPortURL(t *testing.T) {
	if got, err := browserPortURL(nil); err != nil || got != "" {
		t.Fatalf("no override: %q, %v", got, err)
	}
	for port, want := range map[int]string{80: "http://localhost:80", 8080: "http://localhost:8080", 443: "https://localhost:443", 8443: "https://localhost:8443"} {
		if got, err := browserPortURL(&port); err != nil || got != want {
			t.Errorf("port %d: got %q, %v, want %q", port, got, err, want)
		}
	}
	for _, port := range []int{-1, 0, 65536} {
		if _, err := browserPortURL(&port); err == nil {
			t.Errorf("accepted port %d", port)
		}
	}
}
