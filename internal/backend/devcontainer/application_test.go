package devcontainer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
)

func TestApplicationRootCommand(t *testing.T) {
	dir := t.TempDir()
	docker := filepath.Join(dir, "docker")
	// Only the protected system-path probe should run during construction.
	script := `#!/bin/sh
[ "$1 $2 $3 $4 $5" = "exec -i -u 0 cid" ] || exit 1
[ "$6 $7 $8 $9" = "/usr/bin/env -i HOME=/root PATH=/usr/bin:/bin" ] || exit 1
[ "$PROBE" = ready ] || exit 1
echo ready
`
	if err := os.WriteFile(docker, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	b := New()
	if _, err := b.ApplicationRootCommand(t.Context(), "cid", false); err == nil {
		t.Fatal("unverified root helper")
	}
	t.Setenv("PROBE", "ready")
	cmd, err := b.ApplicationRootCommand(t.Context(), "cid", false)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{"docker", "exec", "-i", "-u", "0", "cid"}, fleetlaunch.RootApplicationArgv()...)
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("unexpected command %q", cmd.Args)
	}
}

func TestApplicationCopyPinsSessionUser(t *testing.T) {
	dir := t.TempDir()
	cli := filepath.Join(dir, "devcontainer")
	if err := os.WriteFile(cli, []byte(`#!/bin/sh
while [ "$#" -gt 0 ]; do
  if [ "$1" = --container-id ] && [ "$2" = recorded ]; then exec /bin/cat >/dev/null; fi
  shift
done
exit 1
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, root := range []bool{false, true} {
		b := applicationBackend{DevcontainerBackend: New(), ctx: t.Context(), id: "recorded", root: root}
		if err := b.CopyFile(dir, strings.NewReader("helper"), "/tmp/install", 0600); err != nil {
			t.Fatal(err)
		}
	}
}
