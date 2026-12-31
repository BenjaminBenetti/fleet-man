package appview

import (
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// A route contains only addresses and aliases from the current, scoped
// discovery. It never contains a container's environment or arguments.
type Route struct {
	Network, Node string
	Hosts         []string
}

// Routes is immutable. Keep names local to a network: "db" can belong to
// two different projects. Never do a DNS lookup from a telemetry attribute.
type Routes struct {
	networks map[string][]string
	hosts    map[string]map[string]string
}

func NewRoutes(entries []Route) *Routes {
	r := &Routes{networks: make(map[string][]string), hosts: make(map[string]map[string]string)}
	for _, e := range entries {
		r.networks[e.Node] = append(r.networks[e.Node], e.Network)
		m := r.hosts[e.Network]
		if m == nil {
			m = make(map[string]string)
			r.hosts[e.Network] = m
		}
		for _, name := range e.Hosts {
			name = strings.ToLower(name)
			if owner, ok := m[name]; ok && owner != e.Node {
				m[name] = "" // ambiguous
			} else {
				m[name] = e.Node
			}
		}
	}
	return r
}

func (r *Routes) resolve(node, host string) string {
	if r == nil {
		return ""
	}
	var result string
	for _, network := range r.networks[node] {
		owner, ok := r.hosts[network][host]
		if !ok {
			continue
		}
		if owner == "" || result != "" && owner != result {
			return ""
		}
		result = owner
	}
	if result == node {
		return ""
	}
	return result
}

var hostName = regexp.MustCompile(`^[a-z0-9_](?:[a-z0-9_.-]{0,251}[a-z0-9_])?$`)

func peerHost(s string) string {
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		s = u.Hostname()
	} else if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.TrimSuffix(strings.ToLower(s), ".")
	if ip, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		if ip.IsLoopback() || ip.IsUnspecified() {
			return ""
		}
		return ip.Unmap().String()
	}
	if s == "localhost" || !hostName.MatchString(s) || display(s) != s {
		return ""
	}
	return s
}

const ExternalPrefix = "external/"

var peerKeys = []string{"server.address", "net.peer.name", "network.peer.address", "net.peer.ip", "net.sock.peer.addr", "peer.service", "http.host", "url.full", "http.url"}

func (r *Routes) peer(node string, a map[string]string) string {
	var external string
	for _, key := range peerKeys {
		host := peerHost(a[key])
		if host == "" {
			continue
		}
		if target := r.resolve(node, host); target != "" {
			return target
		}
		if external == "" && strings.Contains(host, ".") {
			if ip, err := netip.ParseAddr(host); err != nil || !ip.IsPrivate() && ip.IsGlobalUnicast() {
				external = ExternalPrefix + host
			}
		}
	}
	return external
}

var callerKeys = []string{"client.address", "network.peer.address", "net.sock.peer.addr", "net.peer.ip", "http.client_ip"}

func (r *Routes) caller(node, kind string, a map[string]string) string {
	var caller string
	if kind == "consumer" {
		// On messaging spans server.address identifies the broker.
		// On request spans it identifies the server itself.
		caller = r.resolve(node, peerHost(a["server.address"]))
	}
	for _, key := range callerKeys {
		if peer := r.resolve(node, peerHost(a[key])); peer != "" {
			if caller != "" && peer != caller {
				return "" // conflicting client and proxy addresses
			}
			caller = peer
		}
	}
	return caller
}
