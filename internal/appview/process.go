package appview

import (
	"bufio"
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Only TCP listeners in the instance's own network namespace. No connection
// tracking or active probes. Walking the processes is more expensive, so do
// it when a listener changes (including a new socket on the same port).
func watchProcesses(ctx context.Context, publish func(part)) {
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	var last map[string]listener
	for {
		now := listeners("/proc")
		if last == nil || !maps.Equal(last, now) {
			publish(listeningProcesses(ctx, "/proc", now))
			last = now
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type listener struct {
	port  uint32
	local bool
}

// Match /proc/<pid>/fd symlink targets to the socket inodes in /proc/net.
// Linux prints IPs as native-endian 32-bit words (fleet runs on amd64/arm64).
func listeners(root string) map[string]listener {
	out := make(map[string]listener)
	for _, table := range []string{"tcp", "tcp6"} {
		f, err := os.Open(filepath.Join(root, "net", table))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 || fields[3] != "0A" || fields[9] == "0" { // LISTEN
				continue
			}
			addr, raw, _ := strings.Cut(fields[1], ":")
			port, err := strconv.ParseUint(raw, 16, 16)
			if err != nil || port == 0 {
				continue
			}
			l := listener{port: uint32(port)}
			switch addr {
			case "00000000", "0100007F", // 0.0.0.0, 127.0.0.1
				"00000000000000000000000000000000", // ::
				"00000000000000000000000001000000", // ::1
				"0000000000000000FFFF00000100007F": // ::ffff:127.0.0.1
				l.local = true
			}
			out["socket:["+fields[9]+"]"] = l
		}
		f.Close()
	}
	return out
}

// Display only the executable's basename. Both argv and comm may have been
// set to a command line with secrets. Compare mount namespaces too: a nested
// container with --network host has listeners in the instance's TCP table.
func listeningProcesses(ctx context.Context, root string, sockets map[string]listener) part {
	var view part
	mount, err := os.Readlink(filepath.Join(root, "self/ns/mnt"))
	if err != nil || len(sockets) == 0 {
		return view
	}
	entries, _ := os.ReadDir(root)
	seen := make(map[uint32]bool)
	names := make(map[string]int)
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if ns, _ := os.Readlink(filepath.Join(dir, "ns/mnt")); ns != mount {
			continue
		}
		exe, err := os.Readlink(filepath.Join(dir, "exe"))
		exe = strings.TrimSuffix(exe, " (deleted)")
		if err != nil || infrastructure(exe) {
			continue
		}
		var ports, published []uint32
		fds, _ := os.ReadDir(filepath.Join(dir, "fd"))
		for _, fd := range fds {
			link, _ := os.Readlink(filepath.Join(dir, "fd", fd.Name()))
			if l, ok := sockets[link]; ok {
				ports = append(ports, l.port)
				if l.local {
					published = append(published, l.port)
				}
			}
		}
		slices.Sort(ports)
		slices.Sort(published)
		if len(ports) == 0 || seen[ports[0]] || infrastructureScript(dir, exe) {
			continue
		}
		// Workers often inherit a parent's sockets. A port is also a more
		// stable key than a PID through restarts by a development server.
		seen[ports[0]] = true
		r := identify(Facts{Argv: []string{exe}})
		if strings.Contains(exe, "/go-build") && strings.Contains(exe, "/exe/") {
			r.Runtime = "go"
		}
		name := filepath.Base(exe)
		names[name]++
		view.Nodes = append(view.Nodes, &fleetgrpc.AppNode{
			Id: "process/" + strconv.Itoa(int(ports[0])), Name: name,
			Kind: "process", Group: "instance", Status: "running",
			Product: r.Product, Runtime: r.Runtime, Actions: []string{"shell"},
			Ports: slices.Compact(ports), Published: slices.Compact(published),
		})
	}
	// Several development servers often use the same interpreter.
	for _, n := range view.Nodes {
		if names[n.Name] > 1 {
			n.Name += " :" + strconv.Itoa(int(n.Ports[0]))
		}
	}
	if len(view.Nodes) > 0 {
		view.Groups = []*fleetgrpc.AppGroup{{Id: "instance", Name: "This instance", Kind: "instance"}}
	}
	return view
}

func infrastructure(exe string) bool {
	switch filepath.Base(exe) {
	case "fleet", "fleetd", "fleet-pod", "tmux", "sshd", "ssh", "ssh-agent", "gpg-agent", "systemd",
		"docker-proxy", "dockerd", "containerd", "buildkitd", "rootlesskit", "rootlessport", "pasta", "slirp4netns", "kubectl",
		"pulseaudio", "Xtigervnc", "Xvnc", "Xwayland", "kdeconnectd",
		"code-server", "code-server-insiders", "coder", "coder-agent", "claude", "codex", "copilot", "gemini":
		return true
	}
	for _, dir := range []string{
		"/.vscode-server/", "/.vscode-server-insiders/", "/.cursor-server/", "/code-server/", "/.fleet/bin/",
		"/vscode/vscode-server/", "/vscode/vscode-server-insiders/",
		"/.local/share/claude/versions/", "/node_modules/@anthropic-ai/claude-code/", "/node_modules/@openai/codex/",
		"/node_modules/@github/copilot/", "/node_modules/@google/gemini-cli/",
	} {
		if strings.Contains(exe, dir) {
			return true
		}
	}
	return false
}

// Some agents use the system Node rather than a bundled executable.
// Check just the script path locally. Never use an argument as a name,
// or hide a user's server launched from an editor, agent or tmux pane.
func infrastructureScript(dir, exe string) bool {
	switch filepath.Base(exe) {
	case "node", "nodejs", "bun":
	default:
		return false
	}
	f, err := os.Open(filepath.Join(dir, "cmdline"))
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReader(f)
	if _, err := r.ReadSlice(0); err != nil {
		return false
	}
	// Editors often pass Node flags before the script. Stop at the
	// entry point, never search a user's arguments for tool names.
	for range 32 {
		raw, err := r.ReadSlice(0)
		if err != nil || len(raw) <= 1 {
			return false
		}
		word := string(raw[:len(raw)-1])
		if word[0] != '-' {
			return infrastructure(word)
		}
		option, _, inline := strings.Cut(word, "=")
		switch option {
		case "-", "-e", "--eval", "-p", "--print":
			return false
		case "-r", "--require", "--import", "--loader", "--experimental-loader":
			if !inline {
				if _, err := r.ReadSlice(0); err != nil {
					return false
				}
			}
		}
	}
	return false
}
