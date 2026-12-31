package appview

import (
	"net"

	"golang.org/x/sys/unix"
)

// A socket mounted from the host can be opened inside the instance,
// but its listening process has no PID in the instance's namespace.
func localEnginePeer(c net.Conn) bool {
	sock, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	fd, err := sock.SyscallConn()
	if err != nil {
		return false
	}
	var local bool
	err = fd.Control(func(fd uintptr) {
		peer, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		local = err == nil && peer.Pid > 0
	})
	return err == nil && local
}
