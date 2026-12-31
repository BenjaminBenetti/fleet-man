package appview

import (
	"net"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// A socket mounted from the host can be opened inside the instance,
// but its listening process has no PID in the instance's namespace.
// A proxy can also be running *inside* the instance. When the engine
// cannot identify the instance, require a direct local engine listener.
func localEnginePeer(c net.Conn) bool {
	sock, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	fd, err := sock.SyscallConn()
	if err != nil {
		return false
	}
	var pid int
	err = fd.Control(func(fd uintptr) {
		peer, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err == nil {
			pid = int(peer.Pid)
		}
	})
	if err != nil || pid <= 0 {
		return false
	}
	if pid == os.Getpid() {
		return true
	}
	// A non-root workspace user can read comm even when the engine
	// belongs to root and /proc/PID/exe is inaccessible.
	comm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return false
	}
	switch strings.TrimSpace(string(comm)) {
	case "dockerd", "podman":
		return true
	}
	return false
}
