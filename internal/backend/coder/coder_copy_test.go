package coder

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRemoteStageNameUnique confirms the remote scp staging name lives in the
// fixed metacharacter-free /tmp dir (so the unquoted scp operand is transport-
// safe regardless of the destination), differs across calls (so concurrent
// copies don't collide), and carries no shell metacharacters.
func TestRemoteStageNameUnique(t *testing.T) {
	a, b := remoteStageName(), remoteStageName()
	if a == b {
		t.Fatalf("stage names collide: %q", a)
	}
	for _, n := range []string{a, b} {
		if !strings.HasPrefix(n, coderStageDir+"/.fleet-scp.") {
			t.Errorf("stage name %q is not in the fixed staging dir %q", n, coderStageDir)
		}
		if strings.ContainsAny(n, " \t'\"$`\\*?(){}[]") {
			t.Errorf("stage name %q contains a shell metacharacter (unsafe as an unquoted scp operand)", n)
		}
	}
}

// TestLocalFileForCopyOsFile confirms an *os.File source is scp'd directly (its
// path reused, no buffering copy) so staging the already-on-disk fleet binary
// doesn't pay an extra full-size temp write.
func TestLocalFileForCopyOsFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(src, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	path, cleanup, err := localFileForCopy(f)
	if err != nil {
		t.Fatalf("localFileForCopy: %v", err)
	}
	defer cleanup()
	if path != src {
		t.Fatalf("path = %q, want the source path %q (no buffering)", path, src)
	}
	// Cleanup for the direct path is a no-op: the source must survive it.
	cleanup()
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("direct-path cleanup removed the source: %v", err)
	}
}

// TestLocalFileForCopyReader confirms a non-file reader is buffered to a host
// temp whose bytes match, and that cleanup removes it.
func TestLocalFileForCopyReader(t *testing.T) {
	content := []byte("buffer me\x00please")
	path, cleanup, err := localFileForCopy(bytes.NewReader(content))
	if err != nil {
		t.Fatalf("localFileForCopy: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read temp: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("buffered content = %q, want %q", got, content)
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cleanup did not remove temp %q (err %v)", path, err)
	}
}

func TestCopyFileTargetsRegisteredWorkspace(t *testing.T) {
	dir := t.TempDir()
	// The devcontainer agent goes offline after the lookup. Do not
	// run any of this transfer's commands on the parent workspace.
	for name, body := range map[string]string{
		"coder": `case "$1" in
list)
  [ ! -e "$MARK" ] || exit 1
  : >"$MARK"
  echo '[{"name":"custom","latest_build":{"resources":[{"agents":[{"name":"dev","parent_id":"main","status":"connected"}]}]}}]' ;;
ssh) [ "$2" = custom.dev ] ;;
*) exit 1 ;;
esac`,
		"scp": `for dest do :; done; case "$dest" in custom.dev:/tmp/.fleet-scp.*) ;; *) exit 1 ;; esac`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("MARK", filepath.Join(dir, "resolved"))
	t.Setenv("SSH_AUTH_SOCK", "")
	const workspace = "/workspaces/shop/alpha/shop"
	for _, id := range []string{"custom.dev", "custom"} {
		b := New()
		b.RegisterName(workspace, id)
		if err := b.CopyFile(workspace, strings.NewReader("helper"), "/tmp/fleet", 0600); err != nil {
			t.Fatalf("registered %s: %v", id, err)
		}
	}
}

func TestCancelledApplicationTransferRemovesPartialFile(t *testing.T) {
	dir := t.TempDir()
	for name, script := range map[string]string{
		"scp": `for dest do :; done
echo "${dest#custom.dev:}" >"$MARK"
exec /bin/sleep 5`,
		"coder": `[ "$1 $2 $3" = "ssh --disable-autostart custom.dev" ] || exit 1
for script do :; done
case "$script" in
  mkdir*) ;;
  "rm -f "*) echo "$script" >"$MARK.cleaned" ;;
  *) exit 1 ;;
esac`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	mark := filepath.Join(dir, "partial")
	t.Setenv("MARK", mark)
	t.Setenv("PATH", dir)
	t.Setenv("SSH_AUTH_SOCK", "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := New().ForApplication(ctx, "custom.dev")
	done := make(chan error, 1)
	go func() { done <- b.CopyFile(dir, strings.NewReader("helper"), "/tmp/fleet", 0700) }()
	var path []byte
	deadline := time.After(5 * time.Second)
	for len(path) == 0 {
		select {
		case err := <-done:
			t.Fatalf("transfer ended before cancellation: %v", err)
		case <-deadline:
			t.Fatal("scp did not start")
		case <-time.After(time.Millisecond):
			path, _ = os.ReadFile(mark)
		}
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled transfer succeeded")
	}
	cleanup, err := os.ReadFile(mark + ".cleaned")
	if err != nil || !bytes.Contains(cleanup, bytes.TrimSpace(path)) {
		t.Errorf("partial file %q left behind on the selected agent", bytes.TrimSpace(path))
	}
}
