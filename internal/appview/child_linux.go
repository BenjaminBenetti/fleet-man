package appview

import "syscall"

// Even SIGKILL of the helper must stop an attached kubectl proxy.
func killOnParentExit(attr *syscall.SysProcAttr) {
	attr.Pdeathsig = syscall.SIGKILL
}
