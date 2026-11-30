package electron

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// SandboxArgs are the arguments Electron needs where Chromium's sandbox cannot
// start: as root, or where unprivileged user namespaces are off (the
// downloaded runtime has no setuid helper to fall back on). The GUI shows only
// its own bundled pages.
func SandboxArgs() []string {
	if os.Geteuid() == 0 || !userNamespaces() {
		return []string{"--no-sandbox"}
	}
	return nil
}

func userNamespaces() bool {
	for path, off := range map[string]string{
		"/proc/sys/kernel/apparmor_restrict_unprivileged_userns": "1",
		"/proc/sys/kernel/unprivileged_userns_clone":             "0",
		"/proc/sys/user/max_user_namespaces":                     "0",
	} {
		if raw, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(raw)) == off {
			return false
		}
	}
	cmd := exec.Command("true")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	return cmd.Run() == nil
}
