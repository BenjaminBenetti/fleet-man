package electron

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionMatchesPackage(t *testing.T) {
	body, err := os.ReadFile("../../../gui/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Dev map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(body, &pkg); err != nil {
		t.Fatal(err)
	}
	if got := pkg.Dev["electron"]; got != Version {
		t.Fatalf("gui/package.json has Electron %s, the launcher %s", got, Version)
	}
}

func TestEveryReleasePlatformHasAChecksum(t *testing.T) {
	for _, p := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}} {
		sum, err := hex.DecodeString(checksums[platformName(p[0], p[1])])
		if err != nil || len(sum) != sha256.Size {
			t.Errorf("%s: checksum %x, %v", platformName(p[0], p[1]), sum, err)
		}
	}
}

type entry struct {
	name, body string
	mode       os.FileMode
}

func archive(t *testing.T, entries ...entry) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstall(t *testing.T) {
	t.Setenv(EnvPath, "")
	dir := t.TempDir()
	old := filepath.Join(dir, "1.0.0-linux-x64")
	if err := os.Mkdir(old, 0o755); err != nil {
		t.Fatal(err)
	}
	zipped := archive(t,
		entry{"electron", "#!/bin/sh\n", 0o755},
		entry{"lib/a", "a", 0o644},
		entry{"lib/link", "a", os.ModeSymlink | 0o777},
	)
	bin, err := install(zipped, dir, platformName("linux", "amd64"))
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, Version+"-linux-x64")
	if fi, err := os.Stat(filepath.Join(target, "electron")); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Fatalf("%s: %v, %v", bin, fi, err)
	}
	if link, err := os.Readlink(filepath.Join(target, "lib", "link")); err != nil || link != "a" {
		t.Fatalf("link %q, %v", link, err)
	}
	if _, err := os.Stat(filepath.Join(target, ".complete")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("the previous release is still there: %v", err)
	}
}

func TestUnzipStaysInside(t *testing.T) {
	for _, e := range []entry{
		{"../out", "x", 0o644},
		{"/abs", "x", 0o644},
		{"link", "../../etc/passwd", os.ModeSymlink | 0o777},
		{"link", "/etc/passwd", os.ModeSymlink | 0o777},
	} {
		if err := unzip(archive(t, e), t.TempDir()); err == nil {
			t.Errorf("%s -> %s was unpacked", e.name, e.body)
		}
	}
}

func TestDownloadVerifies(t *testing.T) {
	body := []byte("electron")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	sum := sha256.Sum256(body)
	good := hex.EncodeToString(sum[:])
	for _, tc := range []struct {
		path, sum string
		ok        bool
	}{{"/ok", good, true}, {"/ok", strings.Repeat("0", 64), false}, {"/gone", good, false}} {
		var into bytes.Buffer
		var last int64
		err := download(context.Background(), srv.URL+tc.path, tc.sum, &into, func(done, _ int64) { last = done })
		if (err == nil) != tc.ok {
			t.Errorf("%s %s: %v", tc.path, tc.sum[:4], err)
		}
		if tc.ok && (into.String() != string(body) || last != int64(len(body))) {
			t.Errorf("got %q, progress %d", into.String(), last)
		}
	}
}

func TestFindUsesTheEnvironment(t *testing.T) {
	t.Setenv(EnvPath, "/opt/electron")
	if got, ok := Find(t.TempDir()); !ok || got != "/opt/electron" {
		t.Fatalf("%q, %v", got, ok)
	}
	t.Setenv(EnvPath, "")
	if got, ok := Find(t.TempDir()); ok {
		t.Fatalf("found %q in an empty folder", got)
	}
}
