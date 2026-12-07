// Package codeserver pins the code-server release the GUI's editor panels run
// in instances (VS Code for the web, github.com/coder/code-server), and keeps
// its archives in a cache on the daemon's host: each is downloaded once,
// verified against its pinned checksum, and copied into instances from there.
package codeserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Version is the code-server release instances get.
const Version = "4.149.0"

// checksums are the SHA-256 of the release's Linux archives, by GOARCH, as
// GitHub publishes them for its assets.
var checksums = map[string]string{
	"amd64": "2a6afc1696d11214b03ac6114e7a46e87d6454efb022f9d5bee4d1fd10e510c1",
	"arm64": "f9b22c68c3a6a4ecacd06ff6ad800f2913af33c6c87dfa5715f0b54fedbc7067",
}

// baseURL is where releases are downloaded from (a var so tests serve their
// own).
var baseURL = "https://github.com/coder/code-server/releases/download/"

// Progress reports a download; total is 0 when unknown.
type Progress func(done, total int64)

// Supported reports whether there is a release for an instance of arch, a
// GOARCH.
func Supported(arch string) bool {
	_, ok := checksums[arch]
	return ok
}

// ArchiveName is the file name of the release archive for arch.
func ArchiveName(arch string) string {
	return fmt.Sprintf("code-server-%s-linux-%s.tar.gz", Version, arch)
}

// Cached returns the path of arch's archive in dir when it is there.
func Cached(dir, arch string) (string, bool) {
	p := filepath.Join(dir, ArchiveName(arch))
	if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return p, true
}

// locks serializes the downloads of one archive in this process: a second
// caller waits for the first one's and finds it cached.
var locks sync.Map // archive name -> *sync.Mutex

// Ensure returns the path of arch's archive in dir, downloading it there
// first when it is missing. Archives of other versions go once a new one is
// in.
func Ensure(ctx context.Context, dir, arch string, progress Progress) (string, error) {
	sum, ok := checksums[arch]
	if !ok {
		return "", fmt.Errorf("code-server has no release for %s", arch)
	}
	if p, ok := Cached(dir, arch); ok {
		return p, nil
	}
	name := ArchiveName(arch)
	mu, _ := locks.LoadOrStore(name, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if p, ok := Cached(dir, arch); ok {
		return p, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	url := fmt.Sprintf("%sv%s/%s", baseURL, Version, name)
	if err := download(ctx, url, sum, tmp, progress); err != nil {
		return "", fmt.Errorf("download code-server: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	final := filepath.Join(dir, name)
	if err := os.Rename(tmp.Name(), final); err != nil {
		return "", err
	}
	prune(dir)
	return final, nil
}

// prune removes what dir holds of other releases, and downloads that were
// cut short long ago (one under way is recent).
func prune(dir string) {
	entries, _ := os.ReadDir(dir)
	keep := map[string]bool{}
	for arch := range checksums {
		keep[ArchiveName(arch)] = true
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case keep[name]:
		case strings.HasPrefix(name, "code-server-"):
			_ = os.Remove(filepath.Join(dir, name))
		case strings.HasPrefix(name, ".download-"):
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
}

func download(ctx context.Context, url, sum string, into io.Writer, progress Progress) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	h := sha256.New()
	r := io.Reader(resp.Body)
	if progress != nil {
		r = &counter{r: resp.Body, total: max(resp.ContentLength, 0), report: progress}
	}
	if _, err := io.Copy(io.MultiWriter(into, h), r); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("%s: checksum is %s, want %s", url, got, sum)
	}
	return nil
}

// counter reports what was read through it.
type counter struct {
	r           io.Reader
	done, total int64
	report      Progress
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.done += int64(n)
	c.report(c.done, c.total)
	return n, err
}
