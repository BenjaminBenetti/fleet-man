package tap

import (
	"context"
	"net"
	"net/netip"
	"syscall"

	"golang.org/x/sys/unix"
)

// Docker makes the old IP reachable before the connect call returns.
// Bind it while detached so a retry in that interval queues instead of
// receiving ECONNREFUSED. No Accept until the observer verifies the
// endpoint and the helper verifies the new DNS answer. FREEBIND affects
// only this socket. If unavailable, bind normally after reconnection.
func (l relayListeners) bind(ctx context.Context, ips []netip.Addr, ports []uint16) {
	config := net.ListenConfig{Control: func(network, _ string, c syscall.RawConn) error {
		level, opt := unix.IPPROTO_IP, unix.IP_FREEBIND
		if network == "tcp6" {
			level, opt = unix.IPPROTO_IPV6, unix.IPV6_FREEBIND
		}
		var err error
		if e := c.Control(func(fd uintptr) { err = unix.SetsockoptInt(int(fd), level, opt, 1) }); e != nil {
			return e
		}
		return err
	}}
	for _, ip := range ips {
		for _, port := range ports {
			local := netip.AddrPortFrom(ip, port)
			if ln, err := config.Listen(ctx, "tcp", local.String()); err == nil {
				l[local] = ln.(*net.TCPListener)
			}
		}
	}
}
