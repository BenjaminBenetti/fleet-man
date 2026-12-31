//go:build !linux

package appview

import "net"

// The in-instance helper runs on Linux. Other hosts only observe
// siblings, which require a verified instance on the engine.
func localEnginePeer(c net.Conn) bool {
	_, ok := c.(*net.UnixConn)
	return ok
}
