//go:build linux

package devcontainer

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A chown moves a file's ctime even when it names the owner the file already
// has, so an unmoved ctime shows chownTree asked for none.
func TestChownTreeLeavesAnOwnedEntryUntouched(t *testing.T) {
	tree := t.TempDir()
	file := filepath.Join(tree, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var before, after syscall.Stat_t
	if err := syscall.Lstat(file, &before); err != nil {
		t.Fatal(err)
	}

	if err := chownTree(tree, int(before.Uid), int(before.Gid)); err != nil {
		t.Fatalf("chownTree to the current owner: %v", err)
	}
	if err := syscall.Lstat(file, &after); err != nil {
		t.Fatal(err)
	}
	if before.Ctim != after.Ctim {
		t.Errorf("ctime moved from %v to %v: the entry was chowned again", before.Ctim, after.Ctim)
	}
}

// Linux takes any bytes but '/' and NUL in a name, and a repo can carry one
// that is not UTF-8. Such a directory is handed over like any other, with
// what is in it.
func TestChownTreeTakesANameThatIsNotUTF8(t *testing.T) {
	uid, gid := anotherOwner(t)
	tree := t.TempDir()
	odd := filepath.Join(tree, "latin1-\xe9", "caf\xe9.txt")
	if err := os.MkdirAll(filepath.Dir(odd), 0o755); err != nil {
		t.Skipf("this filesystem refuses the name: %v", err)
	}
	if err := os.WriteFile(odd, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := chownTree(tree, uid, gid); err != nil {
		t.Fatalf("chownTree: %v", err)
	}
	for _, name := range []string{filepath.Dir(odd), odd} {
		if gotUID, gotGID := ownerOf(t, name); gotUID != uid || gotGID != gid {
			t.Errorf("%q is %d:%d, want %d:%d", name, gotUID, gotGID, uid, gid)
		}
	}
}
