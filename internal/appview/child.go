package appview

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

// Cancel an in-instance CLI and any plugin it started (Compose, a kubectl
// credential helper) together. The child leads its own process group.
func protectChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	killOnParentExit(cmd.SysProcAttr)
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
}
