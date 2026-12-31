package appview

import (
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// The configured destination is for display. Only the parsed host and
// port drive capture. Exporter headers are not part of the destination.
type exporterConfig struct {
	endpoints []endpoint
	sampled   bool
}

type endpoint struct {
	target            string
	host              string
	port              uint16
	tls, local, alias bool
}

func exporterSettings(i *dockerInspect) exporterConfig {
	var result exporterConfig
	settings := make(map[string]string)
	instrumented := false
	for _, entry := range i.Config.Env {
		key, val, _ := strings.Cut(entry, "=")
		switch key {
		case "OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT":
			settings[key] = strings.TrimSpace(val)
		case "OTEL_SDK_DISABLED", "OTEL_TRACES_SAMPLER", "OTEL_TRACES_SAMPLER_ARG",
			"OTEL_TRACES_EXPORTER", "OTEL_LOGS_EXPORTER", "OTEL_EXPORTER_OTLP_PROTOCOL",
			"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL":
			settings[key] = strings.ToLower(strings.TrimSpace(val))
		case "OTEL_SERVICE_NAME", "OTEL_RESOURCE_ATTRIBUTES":
			instrumented = true
		case "NODE_OPTIONS", "JAVA_TOOL_OPTIONS":
			instrumented = instrumented || strings.Contains(val, "opentelemetry")
		}
	}
	if settings["OTEL_SDK_DISABLED"] == "true" {
		return result
	}
	for _, arg := range append([]string{i.Path}, i.Args...) {
		if strings.Contains(arg, "opentelemetry") {
			instrumented = true
		}
	}
	switch strings.TrimPrefix(settings["OTEL_TRACES_SAMPLER"], "parentbased_") {
	case "always_off":
		result.sampled = true
	case "traceidratio":
		n, err := strconv.ParseFloat(settings["OTEL_TRACES_SAMPLER_ARG"], 64)
		result.sampled = err == nil && n >= 0 && n < 1
	}
	for _, signal := range []string{"TRACES", "LOGS"} {
		exp := settings["OTEL_"+signal+"_EXPORTER"]
		if exp != "" && !slices.Contains(strings.Split(exp, ","), "otlp") {
			continue
		}
		value := func(key string) string {
			if v := settings["OTEL_EXPORTER_OTLP_"+signal+"_"+key]; v != "" {
				return v
			}
			return settings["OTEL_EXPORTER_OTLP_"+key]
		}
		addr, protocol := value("ENDPOINT"), value("PROTOCOL")
		// A signal-specific endpoint doesn't imply another exporter.
		if addr == "" && exp == "" && (signal == "LOGS" || !instrumented && protocol == "" || settings["OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"] != "") {
			continue
		}
		e, ok := parseEndpoint(addr, protocol)
		if !ok {
			continue
		}
		// The helper cannot prove a name is missing if the sender uses
		// its own DNS server, search domains or hosts file entry.
		if len(i.HostConfig.DNS) > 0 || len(i.HostConfig.DNSSearch) > 0 {
			e.alias = false
		}
		for _, extra := range i.HostConfig.ExtraHosts {
			if name, _, _ := strings.Cut(extra, ":"); strings.EqualFold(e.host, name) {
				e.alias = false // explicit non-Docker resolution
			}
		}
		if !slices.Contains(result.endpoints, e) {
			result.endpoints = append(result.endpoints, e)
		}
	}
	return result
}

func parseEndpoint(addr, protocol string) (endpoint, bool) {
	var e endpoint
	target := addr
	if addr == "" {
		addr = "localhost"
	}
	scheme := strings.Contains(addr, "://")
	if !scheme {
		addr = "//" + addr
	}
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return e, false
	}
	e.host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	e.tls = u.Scheme == "https"
	if ip, err := netip.ParseAddr(e.host); err == nil {
		if ip.Zone() != "" {
			return endpoint{}, false // an arbitrary interface string is not part of the destination
		}
		e.host = ip.Unmap().String()
		e.local = ip.IsLoopback() || ip.IsUnspecified()
	} else if hostName.MatchString(e.host) {
		e.local = e.host == "localhost"
		e.alias = !e.local && !strings.Contains(e.host, ".") && len(e.host) <= 63
	} else {
		return endpoint{}, false
	}
	switch {
	case u.Port() != "":
		n, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || n == 0 {
			return endpoint{}, false
		}
		e.port = uint16(n)
	case e.tls:
		e.port = 443
	case scheme:
		e.port = 80
	case strings.HasPrefix(protocol, "http"):
		e.port = 4318
	default:
		e.port = 4317
	}
	if target == "" {
		target = "localhost:" + strconv.Itoa(int(e.port))
	}
	e.target = display(target)
	return e, true
}

func (n dockerNetwork) named(host string) bool {
	matches := func(name string) bool { return strings.EqualFold(host, name) }
	return slices.ContainsFunc(n.Aliases, matches) || slices.ContainsFunc(n.DNSNames, matches)
}

func (c container) named(host string) bool {
	if strings.EqualFold(c.Node.Name, host) || strings.EqualFold(c.Service, host) {
		return true
	}
	for _, n := range c.Networks {
		if n.named(host) {
			return true
		}
	}
	return false
}
