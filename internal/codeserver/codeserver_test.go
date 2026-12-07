package codeserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// serve stands in for GitHub's releases with body as amd64's archive, and
// returns how many downloads it served.
func serve(t *testing.T, body []byte, sum string) *atomic.Int32 {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v"+Version+"/"+ArchiveName("amd64") {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	oldURL, oldSum := baseURL, checksums["amd64"]
	baseURL, checksums["amd64"] = srv.URL+"/", sum
	t.Cleanup(func() { baseURL, checksums["amd64"] = oldURL, oldSum })
	return &hits
}

func sumOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestEnsureDownloadsOnceAndVerifies(t *testing.T) {
	body := []byte("a release archive")
	hits := serve(t, body, sumOf(body))
	dir := t.TempDir()
	var reported int64
	p, err := Ensure(context.Background(), dir, "amd64", func(done, _ int64) { reported = done })
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != string(body) || filepath.Base(p) != ArchiveName("amd64") {
		t.Fatalf("archive %s holds %q", p, got)
	}
	if reported != int64(len(body)) {
		t.Errorf("progress ended at %d, want %d", reported, len(body))
	}
	if _, err := Ensure(context.Background(), dir, "amd64", nil); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Errorf("downloaded %d times, want once", hits.Load())
	}
	if cached, ok := Cached(dir, "amd64"); !ok || cached != p {
		t.Errorf("Cached = %q, %v", cached, ok)
	}
}

func TestEnsureRefusesABadChecksum(t *testing.T) {
	serve(t, []byte("tampered"), sumOf([]byte("the real one")))
	dir := t.TempDir()
	_, err := Ensure(context.Background(), dir, "amd64", nil)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err = %v, want a checksum error", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left %d files behind", len(entries))
	}
}

func TestEnsureSharesOneDownload(t *testing.T) {
	body := []byte("archive")
	hits := serve(t, body, sumOf(body))
	dir := t.TempDir()
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := Ensure(context.Background(), dir, "amd64", nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Errorf("downloaded %d times, want once", hits.Load())
	}
}

func TestEnsureDropsOtherReleases(t *testing.T) {
	body := []byte("archive")
	serve(t, body, sumOf(body))
	dir := t.TempDir()
	old := filepath.Join(dir, "code-server-4.1.0-linux-amd64.tar.gz")
	stale := filepath.Join(dir, ".download-123")
	fresh := filepath.Join(dir, ".download-456")
	for _, p := range []string{old, stale, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(stale, long, long)
	if _, err := Ensure(context.Background(), dir, "amd64", nil); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{old: false, stale: false, fresh: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s kept = %v, want %v", filepath.Base(p), err == nil, want)
		}
	}
}

func TestEnsureRefusesAnUnknownArch(t *testing.T) {
	if _, err := Ensure(context.Background(), t.TempDir(), "riscv64", nil); err == nil {
		t.Fatal("no error for an arch without a release")
	}
	if Supported("riscv64") || !Supported("amd64") || !Supported("arm64") {
		t.Error("Supported is wrong")
	}
}
