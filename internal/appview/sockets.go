package appview

import (
	"bufio"
	"encoding/binary"
	"io"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// proc prints addresses in native-endian 32-bit words, including tcp6.
func procAddress(s string) (netip.AddrPort, bool) {
	raw, port, _ := strings.Cut(s, ":")
	p, err := strconv.ParseUint(port, 16, 16)
	if err != nil || len(raw) != 8 && len(raw) != 32 {
		return netip.AddrPort{}, false
	}
	var b [16]byte
	for i := 0; i < len(raw); i += 8 {
		n, err := strconv.ParseUint(raw[i:i+8], 16, 32)
		if err != nil {
			return netip.AddrPort{}, false
		}
		binary.NativeEndian.PutUint32(b[i/2:], uint32(n))
	}
	ip, ok := netip.AddrFromSlice(b[:len(raw)/2])
	return netip.AddrPortFrom(ip.Unmap(), uint16(p)), ok
}

type socketRow struct {
	local, remote netip.AddrPort
	closed        time.Time
}
type socketTable struct {
	listeners map[netip.AddrPort]bool
	rows      []socketRow
}

func (t *socketTable) read(r io.Reader, now time.Time) {
	if t.listeners == nil {
		t.listeners = make(map[netip.AddrPort]bool)
	}
	sc := bufio.NewScanner(io.LimitReader(r, 8<<20))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 6 {
			continue
		}
		src, ok := procAddress(f[1])
		if !ok {
			continue
		}
		var closed time.Time
		switch f[3] {
		case "0A": // LISTEN
			t.listeners[src] = true
			continue
		case "01": // ESTABLISHED
		case "06": // TIME_WAIT, normally 60 seconds, timer in USER_HZ
			timer, remaining, _ := strings.Cut(f[5], ":")
			n, err := strconv.ParseUint(remaining, 16, 32)
			if timer != "03" || err != nil || n > 6000 {
				continue
			}
			closed = now.Add(-time.Duration(6000-n) * 10 * time.Millisecond)
		default:
			continue
		}
		if dst, ok := procAddress(f[2]); ok {
			t.rows = append(t.rows, socketRow{src, dst, closed})
		}
	}
}

func (t socketTable) listens(a netip.AddrPort) bool {
	// A dual-stack socket is reported only in tcp6. A matching connection
	// to this address is also required before drawing a line.
	return t.listeners[a] || t.listeners[netip.AddrPortFrom(netip.IPv6Unspecified(), a.Port())] ||
		a.Addr().Is4() && t.listeners[netip.AddrPortFrom(netip.IPv4Unspecified(), a.Port())]
}

func readTables(proc string, cs []container, now time.Time) []socketTable {
	tables := make([]socketTable, len(cs))
	dockerParallel(len(cs), func(i int) {
		dir := cs[i].processRoot(proc)
		if dir == nil {
			return
		}
		defer dir.Close()
		for _, path := range []string{"net/tcp", "net/tcp6"} {
			if f, err := dir.Open(path); err == nil {
				tables[i].read(f, now)
				f.Close()
			}
		}
	})
	return tables
}

type ipOwner struct {
	key   string
	index int
	since time.Time
}

type ownership map[netip.Addr]ipOwner

func (previous ownership) observe(cs []container, now time.Time) ownership {
	owners := make(ownership)
	for i, c := range cs {
		if !isLive(c.Node) {
			continue
		}
		for _, network := range c.Networks {
			for _, addr := range []string{network.IPAddress, network.GlobalIPv6Address} {
				ip, err := netip.ParseAddr(addr)
				if err != nil || ip.IsLoopback() || ip.IsUnspecified() {
					continue
				}
				ip = ip.Unmap()
				key := logKey(c)
				if other, ok := owners[ip]; ok && other.key != key {
					owners[ip] = ipOwner{index: -1}
					continue
				}
				since := c.Started
				if prev := previous[ip]; prev.key == key {
					since = prev.since
				} else if previous != nil || since.IsZero() {
					// Includes detach/attach with the same PID and a new IP.
					since = now
				}
				owners[ip] = ipOwner{key, i, since}
			}
		}
	}
	return owners
}

type link struct{ from, to string }

// A compact observation, referring only to the container list that
// supplied the addresses. Do not transport the raw socket tables.
type connection struct {
	From, To int
	Remote   netip.AddrPort
}

func (owners ownership) connectionsBetween(tables []socketTable, visit func(connection)) {
	for index, t := range tables {
		for _, r := range t.rows {
			src, ok := owners[r.local.Addr()]
			dst, found := owners[r.remote.Addr()]
			if !ok || !found || src.index < 0 || dst.index < 0 || src.index != index || index == dst.index {
				continue
			}
			if !r.closed.IsZero() && (r.closed.Before(src.since) || r.closed.Before(dst.since)) {
				continue // a previous owner of a reused address
			}
			if t.listens(r.local) || !tables[dst.index].listens(r.remote) {
				continue
			}
			visit(connection{index, dst.index, r.remote})
		}
	}
}

func (owners ownership) connections(cs []container, tables []socketTable, joined map[string]bool) map[link]bool {
	links := make(map[link]bool)
	owners.connectionsBetween(tables, func(c connection) { c.add(links, cs, joined) })
	return links
}

func (c connection) add(links map[link]bool, cs []container, joined map[string]bool) {
	if c.From < 0 || c.To < 0 || c.From >= len(cs) || c.To >= len(cs) || c.Remote.Port() == 0 {
		return
	}
	client, server := cs[c.From], cs[c.To]
	k := link{client.nodeID(), server.nodeID()}
	if k.from == k.to || joined[client.ID] || joined[server.ID] {
		return
	}
	port := c.Remote.Port()
	plumbing := port == 4317 || port == 4318 || slices.ContainsFunc(client.Exporter.endpoints, func(e endpoint) bool {
		return e.port == port && (e.host == c.Remote.Addr().String() || server.named(e.host))
	})
	// A pair carrying application traffic too must stay visible.
	if was, exists := links[k]; !exists || was {
		links[k] = plumbing
	}
}

func (v *View) sockets(links map[link]bool) {
	ids := make(map[link]string)
	for id, e := range v.Edges {
		ids[link{e.From, e.To}] = id
	}
	for k, plumbing := range links {
		if v.Nodes[k.from] == nil || v.Nodes[k.to] == nil {
			continue
		}
		id := ids[k]
		if id == "" {
			id = k.from + ">" + k.to
		}
		v.Edges[id] = &fleetgrpc.AppEdge{Id: id, From: k.from, To: k.to, Source: "sockets", Plumbing: plumbing}
	}
}
