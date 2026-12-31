package fleetlaunch

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/backend/kubernetes/binstore"
	"github.com/BenjaminBenetti/fleet-man/internal/version"
)

// Exercise the installer as sh in a private home. The local backend also
// maps the transfer path to a temporary directory under the test's control.
type userInstallBackend struct {
	localInstallBackend
	home      string
	afterCopy func() error
}

func (b *userInstallBackend) ExecCommand(string, []string) *backend.Cmd {
	panic("install probes must be quiet")
}

func (b *userInstallBackend) ExecCommandQuiet(workspace string, args []string) *backend.Cmd {
	if args[2] == "uname -s && uname -m" {
		return backend.NewCmd(exec.Command("printf", "Linux\naarch64\n"), nil)
	}
	cmd := b.localInstallBackend.ExecCommand(workspace, args)
	cmd.Env = []string{"HOME=" + b.home, "PATH=/usr/bin:/bin"}
	return cmd
}

func (b *userInstallBackend) CopyFile(workspace string, src io.Reader, path string, mode int) error {
	if mode != 0o600 {
		return errors.New("unverified transfer was executable or public")
	}
	if err := b.localInstallBackend.CopyFile(workspace, src, path, mode); err != nil {
		return err
	}
	if b.afterCopy != nil {
		return b.afterCopy()
	}
	return nil
}

func TestStageUserBinary(t *testing.T) {
	const payload = `#!/bin/sh
[ "$1" = version ] && [ "$PWD" = "$HOME/.fleet/bin" ] || exit 1
printf 'v2\n'
`
	old := version.Version
	version.Version = "v2"
	t.Cleanup(func() { version.Version = old })
	for _, test := range []string{"fresh", "concurrent", "copy", "checksum", "version", "execute", "cancel", "changed"} {
		t.Run(test, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "user's home")
			dir := filepath.Join(home, ".fleet", "bin")
			target := filepath.Join(dir, "fleet")
			var oldFile *os.File
			if test != "fresh" {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("old"), 0o700); err != nil {
					t.Fatal(err)
				}
				f, err := os.Open(target)
				if err != nil {
					t.Fatal(err)
				}
				oldFile = f
				defer oldFile.Close()
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			b := &userInstallBackend{localInstallBackend: localInstallBackend{dir: t.TempDir()}, home: home}
			source := payload
			switch test {
			case "fresh":
				version.Version = "" // development builds print a blank line
				t.Cleanup(func() { version.Version = "v2" })
				source = strings.Replace(payload, "v2", "", 1)
			case "copy":
				b.afterCopy = func() error { return errors.New("sensitive output") }
			case "cancel":
				b.afterCopy = func() error { cancel(); return nil }
			case "checksum":
				b.corruptTransfer = true
			case "version":
				source = strings.Replace(payload, "v2", "sensitive output", 1)
			case "execute":
				source = "#!/bin/sh\necho 'sensitive output' >&2\nexit 1\n"
			}
			artifact := &binstore.Artifact{
				Path:   filepath.Join(t.TempDir(), "binary"),
				Size:   int64(len(source)),
				SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(source))),
			}
			if test == "changed" {
				source += "changed"
			}
			if err := os.WriteFile(artifact.Path, []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
			resolve := func(_ context.Context, arch string) (*binstore.Artifact, error) {
				if arch != "arm64" {
					t.Errorf("wrong architecture: %q", arch)
				}
				return artifact, nil
			}
			want := "old"
			switch test {
			case "fresh":
				want = source
				if err := stageUserBinary(ctx, b, "/ws", resolve); err != nil {
					t.Fatal(err)
				}
			case "concurrent":
				want = payload
				var wg sync.WaitGroup
				for range 5 {
					wg.Go(func() {
						if err := stageUserBinary(ctx, b, "/ws", resolve); err != nil {
							t.Error(err)
						}
					})
				}
				wg.Wait()
			default:
				err := stageUserBinary(ctx, b, "/ws", resolve)
				if err == nil || strings.Contains(err.Error(), "sensitive output") {
					t.Fatalf("expected safe error, got %v", err)
				}
				if test == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatalf("cancelled copy: %v", err)
				}
			}
			if contents, err := os.ReadFile(target); err != nil || string(contents) != want {
				t.Errorf("installed contents %q, %v; want %q", contents, err, want)
			}
			if stat, err := os.Stat(target); err != nil || stat.Mode().Perm() != 0o700 {
				t.Errorf("unexpected permissions: %v, %v", stat, err)
			}
			if oldFile != nil {
				if contents, err := io.ReadAll(oldFile); err != nil || string(contents) != "old" {
					t.Errorf("updated the old inode: %q, %v", contents, err)
				}
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Errorf("unexpected files beside the binary: %v %v", entries, err)
			}
			if entries, err := os.ReadDir(b.dir); err != nil || len(entries) != 0 {
				t.Errorf("transfer files left over: %v %v", entries, err)
			}
		})
	}
}
