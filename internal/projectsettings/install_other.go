//go:build !linux

package projectsettings

// Fleet stages the checkout helper in Linux containers only.
func install(*checkout, Snapshot, []byte) error { return ErrPath }
