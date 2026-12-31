package appview

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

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
	engine, activated := engineProcess(pid)
	return engine || activated && activatedEngine(sock, fd)
}

func engineProcess(pid int) (engine, activated bool) {
	if pid == os.Getpid() {
		return true, false
	}
	// A non-root workspace user can read comm even when the engine
	// belongs to root and /proc/PID/exe is inaccessible.
	comm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return false, false
	}
	switch strings.TrimSpace(string(comm)) {
	case "dockerd", "podman":
		return true, false
	case "systemd":
		return false, true
	}
	return false, false
}

// For an activated socket SO_PEERCRED identifies systemd, which can
// also start a relay. Ask only for a ping until the kernel identifies
// the process writing the response on this very connection.
func activatedEngine(sock *net.UnixConn, fd syscall.RawConn) bool {
	credentials := func(enabled int) error {
		var err error
		if e := fd.Control(func(n uintptr) {
			err = unix.SetsockoptInt(int(n), unix.SOL_SOCKET, unix.SO_PASSCRED, enabled)
		}); e != nil {
			return e
		}
		return err
	}
	if credentials(1) != nil {
		return false
	}
	defer credentials(0)
	if sock.SetDeadline(time.Now().Add(3*time.Second)) != nil {
		return false
	}
	defer sock.SetDeadline(time.Time{})
	if _, err := io.WriteString(sock, "HEAD /_ping HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
		return false
	}
	var first [512]byte
	control := make([]byte, unix.CmsgSpace(unix.SizeofUcred))
	n, size, _, _, err := sock.ReadMsgUnix(first[:], control)
	if err != nil || n == 0 {
		return false
	}
	reader := io.MultiReader(bytes.NewReader(first[:n]), sock)
	r, err := http.ReadResponse(bufio.NewReader(io.LimitReader(reader, 64<<10)), &http.Request{Method: http.MethodHead})
	if err != nil {
		return false
	}
	r.Body.Close()
	messages, err := unix.ParseSocketControlMessage(control[:size])
	if err != nil || len(messages) != 1 || r.StatusCode != http.StatusOK {
		return false
	}
	writer, err := unix.ParseUnixCredentials(&messages[0])
	if err != nil || writer.Pid <= 0 {
		return false
	}
	engine, _ := engineProcess(int(writer.Pid))
	return engine
}
