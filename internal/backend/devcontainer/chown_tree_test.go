package devcontainer

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// anotherOwner returns a uid:gid the test process may chown its own files to
// that differs from what they have now: any pair for root, and for an ordinary
// user its own uid with another of its groups. It skips the test when the
// user has no second group.
func anotherOwner(t *testing.T) (uid, gid int) {
	t.Helper()
	if os.Geteuid() == 0 {
		return 4242, 4343
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Skipf("no group list: %v", err)
	}
	for _, group := range groups {
		if group != os.Getegid() {
			return os.Geteuid(), group
		}
	}
	t.Skip("changing a file's owner needs root or a second group")
	return 0, 0
}

// ownerOf returns the uid:gid of name itself, not of what a link points at.
func ownerOf(t *testing.T, name string) (uid, gid int) {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(name, &st); err != nil {
		t.Fatal(err)
	}
	return int(st.Uid), int(st.Gid)
}

func TestChownTreeChangesEveryEntryAndFollowsNoLink(t *testing.T) {
	uid, gid := anotherOwner(t)
	tree := t.TempDir()
	outside := t.TempDir()

	outsideFile := filepath.Join(outside, "host-file")
	if err := os.WriteFile(outsideFile, []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tree, "src", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "src", "deep", "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	// What a repo may commit, or a container's user leave behind: links out of
	// the tree, to a file and to a directory.
	if err := os.Symlink(outsideFile, filepath.Join(tree, "file-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(tree, "src", "dir-link")); err != nil {
		t.Fatal(err)
	}
	wasUID, wasGID := ownerOf(t, outsideFile)

	if err := chownTree(tree, uid, gid); err != nil {
		t.Fatalf("chownTree: %v", err)
	}

	for _, rel := range []string{".", "src", "src/deep", "src/deep/main.go", "file-link", "src/dir-link"} {
		if gotUID, gotGID := ownerOf(t, filepath.Join(tree, rel)); gotUID != uid || gotGID != gid {
			t.Errorf("%s is %d:%d, want %d:%d", rel, gotUID, gotGID, uid, gid)
		}
	}
	for _, name := range []string{outside, outsideFile} {
		if gotUID, gotGID := ownerOf(t, name); gotUID != wasUID || gotGID != wasGID {
			t.Errorf("%s, outside the tree, became %d:%d", name, gotUID, gotGID)
		}
	}
}

func TestChownTreeReportsAMissingTree(t *testing.T) {
	if err := chownTree(filepath.Join(t.TempDir(), "gone"), os.Geteuid(), os.Getegid()); err == nil {
		t.Fatal("chownTree of a missing directory succeeded")
	}
}
