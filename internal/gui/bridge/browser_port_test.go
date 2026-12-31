package bridge

import "testing"

func TestBrowserPortURL(t *testing.T) {
	if got, err := browserPortURL(nil, nil); err != nil || got != "" {
		t.Fatalf("no override: %q, %v", got, err)
	}
	for port, want := range map[int]string{80: "http://localhost:80", 8080: "http://localhost:8080", 443: "https://localhost:443", 8443: "https://localhost:8443"} {
		if got, err := browserPortURL(&port, nil); err != nil || got != want {
			t.Errorf("port %d: got %q, %v, want %q", port, got, err, want)
		}
	}
	assigned, secure, plain := 50321, 8443, 80
	if got, err := browserPortURL(&assigned, &secure); err != nil || got != "https://localhost:50321" {
		t.Fatalf("forwarded TLS port: %q, %v", got, err)
	}
	if got, err := browserPortURL(&secure, &plain); err != nil || got != "http://localhost:8443" {
		t.Fatalf("forwarded plain port: %q, %v", got, err)
	}
	for _, port := range []int{-1, 0, 65536} {
		if _, err := browserPortURL(&port, nil); err == nil {
			t.Errorf("accepted port %d", port)
		}
		if _, err := browserPortURL(&assigned, &port); err == nil {
			t.Errorf("accepted original port %d", port)
		}
	}
}
