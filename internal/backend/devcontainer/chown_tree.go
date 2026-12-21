package devcontainer

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// chownTree gives dir and everything under it to uid:gid, the way `chown -hR`
// would: a symbolic link is changed itself and never followed.
//
// It works through an os.Root opened on dir, so no name in the tree can lead
// the change outside it. The checkout may hold links to anywhere (a repo is
// free to commit one), and its last owner may have been a container's user.
// The daemon doing this is root, and a chown that followed such a link would
// hand that user a file of the host's.
//
// An entry that already has the owner is left alone, so repeating the
// handover on a rebuild does not touch every file's ctime, which would make
// git re-read the whole tree on its next status. An entry that goes away
// while the tree is walked is skipped.
func chownTree(dir string, uid, gid int) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return chownUnder(root, ".", uid, gid)
}

// chownUnder gives name, a path inside root, and everything under it to
// uid:gid. It lists directories itself rather than walking root.FS(), whose
// io/fs rules refuse a name that is not valid UTF-8: Linux allows those, and
// one such directory in a checkout must not leave the rest of it unowned.
func chownUnder(root *os.Root, name string, uid, gid int) error {
	info, err := root.Lstat(name)
	if err != nil {
		return skipGone(err)
	}
	if !ownedBy(info, uid, gid) {
		if err := root.Lchown(name, uid, gid); err != nil {
			return skipGone(err)
		}
	}
	if !info.IsDir() {
		return nil
	}

	entries, err := readDirIn(root, name)
	if err != nil {
		return skipGone(err)
	}
	for _, entry := range entries {
		if err := chownUnder(root, filepath.Join(name, entry.Name()), uid, gid); err != nil {
			return err
		}
	}
	return nil
}

// readDirIn lists the directory name inside root, closing it before the
// caller descends so a deep tree holds one descriptor at a time.
func readDirIn(root *os.Root, name string) ([]fs.DirEntry, error) {
	dir, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

// skipGone turns the error for an entry that no longer exists into nil, so a
// walk carries on past it, and returns any other error unchanged.
func skipGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// ownedBy reports whether the file info describes already belongs to uid:gid.
func ownedBy(info fs.FileInfo, uid, gid int) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == uid && int(st.Gid) == gid
}
