package deps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		have string
		want bool
	}{
		{"v22.12.0\n", true},
		{"v22.12.1", true},
		{"v22.13.0", true},
		{"v26.15.0", true},
		{"v22.11.9", false},
		{"v18.19.1", false},
		{"v22", false},
		{"v23.0.0-nightly2026", true},
		{"garbage", false},
	}
	for _, c := range cases {
		if got := versionAtLeast(c.have, minNode); got != c.want {
			t.Errorf("versionAtLeast(%q, %q) = %v, want %v", c.have, minNode, got, c.want)
		}
	}
}

func TestNodeReleaseIsPinnedForEachArch(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		folder, url, ok := nodeRelease(arch)
		if !ok || !strings.HasSuffix(url, "/"+nodeVersion+"/"+folder+".tar.gz") || !strings.HasPrefix(folder, "node-"+nodeVersion+"-linux-") {
			t.Errorf("%s: %q %q %v", arch, folder, url, ok)
		}
		if len(nodeSHA256[arch]) != 64 {
			t.Errorf("%s: no checksum", arch)
		}
		if !versionAtLeast(nodeVersion, minNode) {
			t.Errorf("the pinned Node %s is older than the devcontainer CLI's %s", nodeVersion, minNode)
		}
	}
	if _, _, ok := nodeRelease("386"); ok {
		t.Error("a release for 386")
	}
}

// serveNode serves body as the pinned amd64 tarball and pins sum.
func serveNode(t *testing.T, body string, sum string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, ".tar.gz") {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	oldDist, oldSum := nodeDist, nodeSHA256["amd64"]
	nodeDist, nodeSHA256["amd64"] = srv.URL, sum
	t.Cleanup(func() { nodeDist, nodeSHA256["amd64"] = oldDist, oldSum })
}

func TestFetchNodeChecksTheDownload(t *testing.T) {
	sum := sha256.Sum256([]byte("tarball"))
	serveNode(t, "tarball", hex.EncodeToString(sum[:]))
	path, err := fetchNode(context.Background(), t.TempDir(), "amd64", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "tarball" {
		t.Errorf("saved %q", got)
	}

	serveNode(t, "tampered", hex.EncodeToString(sum[:]))
	dir := t.TempDir()
	if _, err := fetchNode(context.Background(), dir, "amd64", io.Discard); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("tampered download: %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left %v behind", left)
	}
}
