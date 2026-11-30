// Package electron provides the Electron runtime the GUI runs on: the pinned
// release, downloaded once and verified.
package electron

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// EnvPath names an Electron binary to use instead of the downloaded one.
const EnvPath = "FLEET_ELECTRON"

// Version is the Electron release the GUI is built for. gui/package.json pins
// the same one for development; TestVersionMatchesPackage holds them together.
const Version = "45.5.0"

// checksums are the SHA-256 of the release archives, from the release's
// SHASUMS256.txt.
var checksums = map[string]string{
	"linux-x64":    "36b44cd0c3d355ee74557bea2353e4539f96e1a09733a52a052bd093134a6142",
	"linux-arm64":  "f2bd21b4167dbf0d27968347127afa6703161fdb513b1f3c61da5de9289cac0a",
	"darwin-x64":   "9ce4b0e25ce95e743b2d8f04ebfbfd76027060ff8b47829de22334fbdbdd4cc4",
	"darwin-arm64": "00d345b061064de7e6e2c02bec7ffa1adb7ef488fe4b673bd8ad3e059a182245",
}

const baseURL = "https://github.com/electron/electron/releases/download/"

// Progress reports a download; total is 0 when unknown.
type Progress func(done, total int64)

func platformName(goos, goarch string) string {
	if goarch == "amd64" {
		goarch = "x64"
	}
	return goos + "-" + goarch
}

// binary is the runtime's executable inside its folder.
func binary(goos, dir string) string {
	if goos == "darwin" {
		return filepath.Join(dir, "Electron.app", "Contents", "MacOS", "Electron")
	}
	return filepath.Join(dir, "electron")
}

// Find returns the Electron binary to run if it is already on this machine.
func Find(dir string) (string, bool) {
	if p := os.Getenv(EnvPath); p != "" {
		return p, true
	}
	target := filepath.Join(dir, Version+"-"+platformName(runtime.GOOS, runtime.GOARCH))
	if _, err := os.Stat(filepath.Join(target, ".complete")); err != nil {
		return "", false
	}
	return binary(runtime.GOOS, target), true
}

// Ensure returns the Electron binary to run, downloading it under dir first
// when it is missing.
func Ensure(ctx context.Context, dir string, progress Progress) (string, error) {
	if p, ok := Find(dir); ok {
		return p, nil
	}
	name := platformName(runtime.GOOS, runtime.GOARCH)
	sum, ok := checksums[name]
	if !ok {
		return "", fmt.Errorf("no Electron for %s: set %s to one", name, EnvPath)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	unlock, err := lock(ctx, filepath.Join(dir, ".lock"))
	if err != nil {
		return "", err
	}
	defer unlock()
	if p, ok := Find(dir); ok { // another process downloaded it meanwhile
		return p, nil
	}
	archive, err := os.CreateTemp(dir, ".download-*.zip")
	if err != nil {
		return "", err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	url := fmt.Sprintf("%sv%s/electron-v%s-%s.zip", baseURL, Version, Version, name)
	if err := download(ctx, url, sum, archive, progress); err != nil {
		return "", fmt.Errorf("download Electron: %w", err)
	}
	return install(archive.Name(), dir, name)
}

func install(archive, dir, name string) (string, error) {
	tmp, err := os.MkdirTemp(dir, ".new-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := unzip(archive, tmp); err != nil {
		return "", fmt.Errorf("unpack Electron: %w", err)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmp, ".complete"), nil, 0o644); err != nil {
		return "", err
	}
	target := filepath.Join(dir, Version+"-"+name)
	if err := os.RemoveAll(target); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", err
	}
	// Earlier releases are dead weight (300 MB each).
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() && filepath.Join(dir, e.Name()) != target && !strings.HasPrefix(e.Name(), ".") {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
	return binary(runtime.GOOS, target), nil
}

// lock takes an exclusive lock on path, waiting for another download.
func lock(ctx context.Context, path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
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

// unzip unpacks archive under dir. Links (the macOS frameworks have them) may
// not lead outside of it.
func unzip(archive, dir string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, f := range z.File {
		if !filepath.IsLocal(f.Name) {
			return fmt.Errorf("unsafe path %q", f.Name)
		}
		if err := unzipFile(f, filepath.Join(dir, filepath.FromSlash(f.Name)), dir); err != nil {
			return err
		}
	}
	return nil
}

func unzipFile(f *zip.File, path, root string) error {
	mode := f.Mode()
	if mode.IsDir() {
		return os.MkdirAll(path, 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	if mode&os.ModeSymlink != 0 {
		link, err := io.ReadAll(io.LimitReader(in, 4096))
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Join(filepath.Dir(path), string(link)))
		if err != nil || filepath.IsAbs(string(link)) || !filepath.IsLocal(rel) {
			return fmt.Errorf("unsafe link %q", f.Name)
		}
		return os.Symlink(string(link), path)
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode.Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
