//go:build !linux

package appview

import "syscall"

// The in-instance helper runs only on Linux.
func killOnParentExit(*syscall.SysProcAttr) {}
