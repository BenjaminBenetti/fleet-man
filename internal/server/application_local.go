package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/control"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// A devcontainer exec holds a Node process and two Docker clients for the
// life of its stdio stream. With the local control mount, let that same
// exec keep running with the accepted socket as stdin and stdout.
// Keep the CLI's remote user, working directory and environment.
func localApplication(ctx context.Context, inst *fleet.Instance, fleetName string, argv []string) net.Conn {
	dir := state.ControlDir(fleetName, inst.Name)
	if !controlDirMounted(dir) {
		return nil
	}
	start, cancel := context.WithTimeout(ctx, appview.Lease)
	defer cancel()
	id := new(instanceListener)
	id.container.Store(inst.ContainerID)
	id.workspace.Store(inst.WorkspaceDir)
	var key appview.AttachKey
	rand.Read(key[:])
	var suffix [8]byte
	rand.Read(suffix[:])
	name := fmt.Sprintf("app-%x", suffix)
	ready := make(chan net.Conn)
	listener, err := listenInstanceSocket(dir, name, "application", id, func(conn net.Conn) {
		// Bind this connection to the specific pinned exec, including
		// across replacements using the same mounted directory.
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		var proof [16]byte
		if _, err := io.ReadFull(conn, proof[:]); err == nil && subtle.ConstantTimeCompare(proof[:], key[:16]) == 1 {
			select {
			case ready <- conn:
				return
			case <-start.Done():
			}
		}
		conn.Close()
	})
	if err != nil {
		return nil
	}
	defer listener.Close()
	b := applicationBackend(start, inst)
	cmd := b.ExecCommandQuiet(inst.WorkspaceDir, append(argv, "sh", "attach", control.ContainerMountDir, name)).Cmd
	cmd.Stdin = bytes.NewReader(key[:])
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case c := <-ready:
		// Once the exec has connected, release the local CLI group. The
		// engine still owns and reaps the actual helper. Confirm the
		// stream survived before using it. Anything else (including an
		// older binary) falls back to the pinned stdio transport.
		cancel()
		<-done
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write(key[16:]); err == nil {
			var ack [1]byte
			if _, err := io.ReadFull(c, ack[:]); err == nil && ack[0] == 1 {
				_ = c.SetDeadline(time.Time{})
				return c
			}
		}
		c.Close()
	case <-done:
	}
	return nil
}
