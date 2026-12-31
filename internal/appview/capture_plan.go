package appview

import (
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
)

// A plan is made from one scoped Docker listing. Keep the current addresses
// and generation together so an engine restart cannot reuse a joined tap.
type capturePlan struct {
	specs              map[string]tapSpec
	owners             ownership
	links              map[link]bool
	routes             []Route
	encrypted, sampled bool
	detail             string
	unserved
}

type unserved struct {
	missing bool
	target  string
}

// Report one stable destination even when several exporters have no
// listener. Reconstruct it only from the parsed host and numeric port.
func (u *unserved) note(host string, ports ...uint16) {
	u.missing = true
	for _, port := range ports {
		addr := net.JoinHostPort(host, strconv.Itoa(int(port)))
		if port != 0 && host != "" && display(addr) == addr && (u.target == "" || addr < u.target) {
			u.target = addr
		}
	}
}

// Socket discovery needs only the current inventory and verified process
// tables. It neither starts a tap nor infers a line from an old trace.
func socketPlan(cs []container, tables []socketTable, prev ownership, now time.Time) (capturePlan, map[string]bool) {
	joined := make(map[string]bool)
	for _, c := range cs {
		if id, ok := strings.CutPrefix(c.Mode, "container:"); ok && isLive(c.Node) {
			joined[id] = true
		}
	}
	owners := prev.observe(cs, now)
	return capturePlan{owners: owners, links: owners.connections(cs, tables, joined)}, joined
}

func captureFor(cs []container, tables []socketTable, drivers map[string]string, prev ownership, now time.Time) capturePlan {
	p, joined := socketPlan(cs, tables, prev, now)
	p.specs = make(map[string]tapSpec)
	p.routes = []Route{}
	peers := make(map[string][]int)
	probing := true
	for i, c := range cs {
		if !isLive(c.Node) {
			continue
		}
		if len(c.Exporter.endpoints) > 0 || isCollector(c) {
			probing = false
		}
		for addr := range tables[i].listeners {
			if addr.Port() == 4317 || addr.Port() == 4318 {
				probing = false
				break
			}
		}
		if id, ok := strings.CutPrefix(c.Mode, "container:"); ok {
			peers[id] = append(peers[id], i)
			continue
		}
		peers[c.ID] = append(peers[c.ID], i)
		for _, name := range slices.Sorted(maps.Keys(c.Networks)) {
			n := c.Networks[name]
			if n.NetworkID == "" || name == "host" || name == "none" {
				continue
			}
			hosts := []string{n.IPAddress, n.GlobalIPv6Address, c.Node.Name, c.Service}
			hosts = append(hosts, n.Aliases...)
			hosts = append(hosts, n.DNSNames...)
			var valid []string
			for _, h := range hosts {
				if host := peerHost(h); host != "" && !slices.Contains(valid, host) && len(valid) < 32 {
					valid = append(valid, host)
				}
			}
			p.routes = append(p.routes, Route{Network: n.NetworkID, Node: c.nodeID(), Hosts: valid})
		}
	}
	for i, c := range cs {
		if !isLive(c.Node) || strings.HasPrefix(c.Mode, "container:") {
			continue
		}
		sender := namespaceSender(cs, peers[c.ID])
		if sender < 0 {
			if joined[c.ID] {
				p.detail = "Some containers share a network address."
			}
			continue
		}
		app := cs[sender]
		p.sampled = p.sampled || app.Exporter.sampled
		ports := []uint16{4317, 4318}
		custom := joined[c.ID]
		for _, network := range c.Networks {
			switch drivers[network.NetworkID] {
			case "ipvlan", "overlay":
				// No frames on the engine's host interfaces.
				custom = true
			}
		}
		for _, e := range app.Exporter.endpoints {
			if e.tls {
				p.encrypted = true
				continue
			}
			ports = append(ports, e.port)
			if e.local {
				custom = true
				if !tables[i].loopback(e.port) {
					p.note(e.host, e.port)
				}
			} else if e.alias {
				p.receiver(cs, tables, c, e, drivers)
			}
		}
		if c.Mode == "host" {
			if len(app.Exporter.endpoints) > 0 {
				p.detail = "Fleet cannot isolate containers on the host network."
			}
			continue
		}
		mode, key := "host", "host"
		if custom {
			mode, key = "container:"+c.ID, logKey(c)
		}
		s := p.specs[key]
		if s.scope.Sources == nil {
			s = tapSpec{mode: mode, scope: tap.Scope{Sources: make(map[netip.Addr]string), Probing: probing}}
			if mode == "host" {
				s.scope.Host = true
				s.scope.BySource = make(map[netip.Addr][]uint16)
			}
		}
		for ip, owner := range p.owners {
			if owner.index == i {
				s.scope.Sources[ip] = app.nodeID()
				if s.scope.Host {
					s.scope.BySource[ip] = ports
				}
			}
		}
		if custom {
			s.scope.Sources[netip.MustParseAddr("127.0.0.1")] = app.nodeID()
			s.scope.Sources[netip.IPv6Loopback()] = app.nodeID()
		}
		if len(s.scope.Sources) > 0 {
			s.scope.Ports = unionPorts(s.scope.Ports, ports...)
			p.specs[key] = s
		}
	}
	return p
}

func isCollector(c container) bool {
	return c.Node.Kind == "collector" || c.Node.Product == "jaeger" || c.Node.Product == "tempo"
}

// Never attribute a shared address to a random container. A lone app
// beside a collector (or the only declared exporter) is unambiguous.
func namespaceSender(cs []container, members []int) int {
	app, exporter := -1, -1
	for _, i := range members {
		c := cs[i]
		if isCollector(c) {
			continue
		}
		if app == -1 {
			app = i
		} else {
			app = -2
		}
		if len(c.Exporter.endpoints) > 0 {
			if exporter >= 0 {
				return -1
			}
			exporter = i
		}
	}
	return max(app, exporter)
}

func unionPorts(ports []uint16, extra ...uint16) []uint16 {
	ports = append(ports, extra...)
	slices.Sort(ports)
	return slices.Compact(ports)
}

func (t socketTable) loopback(port uint16) bool {
	return t.listens(netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port)) ||
		t.listens(netip.AddrPortFrom(netip.IPv6Loopback(), port))
}

// Don't infer an outage if the process or its network isn't visible.
func (t socketTable) closed(n dockerNetwork, port uint16) bool {
	if t.listeners == nil {
		return false
	}
	found := false
	for _, addr := range []string{n.IPAddress, n.GlobalIPv6Address} {
		if ip, err := netip.ParseAddr(addr); err == nil {
			if t.listens(netip.AddrPortFrom(ip.Unmap(), port)) {
				return false
			}
			found = true
		}
	}
	return found
}

func (n dockerNetwork) addresses() []netip.Addr {
	var ips []netip.Addr
	for _, raw := range []string{n.IPAddress, n.GlobalIPv6Address} {
		if ip, err := netip.ParseAddr(raw); err == nil && ip.IsGlobalUnicast() {
			ips = append(ips, ip.Unmap())
		}
	}
	return ips
}

// An existing name, even on a stopped container, belongs to the user.
// Never take the address during an outage or race a collector's restart.
// A Docker network alias cannot help with a host port, external DNS or IP.
func (p *capturePlan) receiver(cs []container, tables []socketTable, sender container, e endpoint, drivers map[string]string) {
	var eligible []string
	found := false
	for network, n := range sender.Networks {
		for i, other := range cs {
			dst, ok := other.Networks[network]
			if !ok || !(dst.named(e.host) || strings.EqualFold(other.Node.Name, e.host) || strings.EqualFold(other.Service, e.host)) {
				continue
			}
			found = true
			if isLive(other.Node) && !tables[i].closed(dst, e.port) {
				return
			}
		}
		if network != "bridge" && network != "default" && n.NetworkID != "" && drivers[n.NetworkID] == "bridge" {
			eligible = append(eligible, network)
		}
	}
	if found || len(eligible) == 0 {
		p.note(e.host, e.port)
		return
	}
	slices.Sort(eligible)
	network := eligible[0]
	n := sender.Networks[network]
	key := "alias/" + n.NetworkID + "/" + e.host
	s := p.specs[key]
	if s.alias == "" {
		s = tapSpec{mode: n.NetworkID, network: network, alias: e.host, scope: tap.Scope{Sources: make(map[netip.Addr]string)}, members: make(map[string]bool)}
		for i, c := range cs {
			if peer, ok := c.Networks[network]; ok && peer.NetworkID == n.NetworkID && isLive(c.Node) {
				s.members[c.ID] = true
				for _, ip := range peer.addresses() {
					if owner, ok := p.owners[ip]; ok && owner.index == i {
						s.scope.Sources[ip] = c.nodeID()
					}
				}
			}
		}
	}
	s.scope.Ports = unionPorts(s.scope.Ports, e.port)
	p.specs[key] = s
}
