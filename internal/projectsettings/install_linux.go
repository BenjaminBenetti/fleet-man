//go:build linux

package projectsettings

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// Install at the directory entry, never through a link. An exchange keeps the
// displaced inode recoverable even if a user saved again between inspection
// and rename. A raced or interrupted exchange leaves the ignored swap, which
// the next inspection keeps in the Git directory (recoverSwap).
func install(c *checkout, s Snapshot, data []byte) error {
	dfd, err := unix.Open(filepath.Join(c.rootDir, ".claude"), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return ErrPath
	}
	parent := os.NewFile(uintptr(dfd), ".claude")
	defer parent.Close()
	info, err := parent.Stat()
	if err != nil || !os.SameFile(info, c.parent) {
		return ErrChanged
	}
	const swap = ".fleet-settings-swap"
	const name = "settings.local.json"
	fd, err := unix.Openat(dfd, swap, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return ErrIgnore
	}
	f := os.NewFile(uintptr(fd), swap)
	_, err = f.Write(data)
	staged, statErr := f.Stat()
	cerr := f.Close()
	if err != nil || statErr != nil || cerr != nil {
		return ErrIgnore
	}
	flags := uint(unix.RENAME_EXCHANGE)
	if s.Kind == "missing" {
		flags = unix.RENAME_NOREPLACE
	}
	if err := unix.Renameat2(dfd, swap, dfd, name, flags); err != nil {
		_ = unix.Unlinkat(dfd, swap, 0)
		if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) {
			return ErrAtomic
		}
		if errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist) {
			return ErrChanged
		}
		return ErrIgnore
	}
	if s.Kind == "missing" {
		return nil
	}
	// Restore the racing writer's entry while the pathname still holds our
	// untouched temp inode. The next pass sees and merges the racing save.
	conflict := func() error {
		if current, err := c.tree.Lstat(leaf); err == nil && os.SameFile(current, staged) && current.ModTime().Equal(staged.ModTime()) && current.Size() == staged.Size() {
			_ = unix.Renameat2(dfd, swap, dfd, name, unix.RENAME_EXCHANGE)
		}
		return ErrChanged
	}
	var st unix.Stat_t
	old := c.info.Sys().(*syscall.Stat_t)
	if unix.Fstatat(dfd, swap, &st, unix.AT_SYMLINK_NOFOLLOW) != nil || uint64(st.Dev) != uint64(old.Dev) || st.Ino != old.Ino {
		return conflict()
	}
	if s.Kind == "regular" {
		fd, err := unix.Openat(dfd, swap, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			return conflict()
		}
		displaced := os.NewFile(uintptr(fd), swap)
		b, err := ReadBounded(displaced, MaxDocument)
		displaced.Close()
		if err != nil || !bytes.Equal(b, s.Data) {
			return conflict()
		}
	}
	if err := unix.Unlinkat(dfd, swap, 0); err != nil {
		return ErrChanged
	}
	return nil
}
