package appview

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestListeningProcesses(t *testing.T) {
	root := t.TempDir()
	put := func(name, value string, symlink bool) {
		t.Helper()
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if symlink {
			if err := os.Symlink(value, file); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	process := func(pid, ns, exe string, sockets ...int) {
		t.Helper()
		put(pid+"/ns/mnt", ns, true)
		put(pid+"/exe", exe, true)
		put(pid+"/cmdline", "postgres\x00--secret\x00must-not-appear\x00", false)
		put(pid+"/comm", "postgres secret", false)
		for i, inode := range sockets {
			put(pid+"/fd/"+strconv.Itoa(i), fmt.Sprintf("socket:[%d]", inode), true)
		}
	}
	row := func(addr, state string, inode int) string {
		return fmt.Sprintf("0: %s 0:0 %s 0:0 00:00 0 1000 0 %d\n", addr, state, inode)
	}
	// The same port on both address families, another bound only to
	// 10.0.0.2 and an established connection.
	put("self/ns/mnt", "mnt:[1]", true)
	var tcp strings.Builder
	tcp.WriteString("sl local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n")
	tcp.WriteString(row("00000000:0BB8", "0A", 400))
	tcp.WriteString(row("0200000A:1F90", "0A", 401))
	tcp.WriteString(row("0100007F:0080", "01", 402))
	for i := 403; i <= 410; i++ {
		tcp.WriteString(row(fmt.Sprintf("0100007F:%04X", i), "0A", i))
	}
	put("net/tcp", tcp.String(), false)
	put("net/tcp6", row("00000000000000000000000000000000:0BB8", "0A", 440)+
		row("00000000000000000000000001000000:18EB", "0A", 441), false)
	process("10", "mnt:[1]", "/path/to/node", 401, 402, 400, 440)
	process("11", "mnt:[1]", "/path/to/node", 400) // inherited
	process("12", "mnt:[2]", "/app", 403)          // nested container with host networking
	process("13", "mnt:[1]", "/usr/bin/fleet", 404)
	process("14", "mnt:[1]", "/usr/bin/docker-proxy", 405)
	process("15", "mnt:[1]", "/home/.vscode-server/bin/version/node", 406)
	process("16", "mnt:[1]", "/usr/bin/kubectl", 407)
	process("17", "mnt:[1]", "/usr/bin/redis-server", 441)
	process("18", "mnt:[1]", "/tmp/go-build234/b001/exe/orders (deleted)", 408)
	process("19", "mnt:[1]", "/usr/bin/sshd", 409)
	process("21", "mnt:[1]", "/usr/local/bin/coder", 410)
	view := listeningProcesses(t.Context(), root, listeners(root))
	if len(view.Groups) != 1 || view.Groups[0].Kind != "instance" || len(view.Nodes) != 3 {
		t.Fatalf("unexpected groups %v or nodes %v", view.Groups, view.Nodes)
	}
	for _, n := range view.Nodes {
		if n.Group != view.Groups[0].Id || n.Status != "running" || n.Kind != "process" || !slices.Equal(n.Actions, []string{"shell"}) || n.Shell != nil {
			t.Errorf("bad process: %v", n)
		}
	}
	n := view.Nodes[0]
	if n.Name != "node" || n.Runtime != "nodejs" || n.Product != "" || !slices.Equal(n.Ports, []uint32{3000, 8080}) || !slices.Equal(n.Published, []uint32{3000}) {
		t.Errorf("bad Node.js process: %v", n)
	}
	if r := view.Nodes[1]; r.Product != "redis" || !slices.Equal(r.Published, []uint32{6379}) {
		t.Errorf("bad IPv6 process: %v", r)
	}
	if g := view.Nodes[2]; g.Runtime != "go" || g.Name != "orders" {
		t.Errorf("bad Go process: %v", g)
	}
	process("20", "mnt:[1]", "/path/to/node", 500)
	put("net/tcp", tcp.String()+row("0100007F:1435", "0A", 500), false)
	two := listeningProcesses(t.Context(), root, listeners(root))
	if len(two.Nodes) != 4 || two.Nodes[0].Name != "node :3000" || two.Nodes[3].Name != "node :5173" {
		t.Errorf("ambiguous process names: %v", two.Nodes)
	}
	put("net/tcp", row("0100007F:0BB8", "0A", 500), false)
	put("net/tcp6", "", false)
	after := listeningProcesses(t.Context(), root, listeners(root))
	if len(after.Nodes) != 1 || after.Nodes[0].Id != n.Id {
		t.Errorf("process restart changed identity: %v", after.Nodes)
	}
	put("net/tcp", "", false)
	empty := listeningProcesses(t.Context(), root, listeners(root))
	if len(empty.Nodes) != 0 || len(empty.Groups) != 0 {
		t.Errorf("stale process: %+v", empty)
	}

	// Real agents and editors can listen themselves or use the system
	// Node binary. Their user applications still belong on the map.
	sockets := map[string]listener{}
	for i, p := range []struct{ exe, script string }{
		{"/usr/bin/tmux", ""}, {"/usr/bin/ssh-agent", ""}, {"/usr/bin/gpg-agent", ""},
		{"/usr/bin/Xtigervnc", ""}, {"/usr/bin/kdeconnectd", ""}, {"/usr/bin/Xwayland", ""},
		{"/usr/bin/rootlessport", ""}, {"/usr/bin/pasta", ""},
		{"/tmp/coder-agent", ""}, {"/opt/fleet/fleet-pod", ""},
		{"/bin/codex", ""}, {"/bin/claude", ""}, {"/home/a/.local/share/claude/versions/2.1.0", ""},
		{"/usr/bin/node", "/home/a/.vscode-server/bin/123/out/server-main.js"},
		{"/vscode/vscode-server/bin/linux-x64-abc/node", ""},
		{"/vscode/vscode-server-insiders/bin/linux-x64-abc/node", ""},
		{"/usr/bin/node", "--no-warnings\x00--dns-result-order=ipv4first\x00/home/a/.vscode-server/bin/123/out/server-main.js"},
		{"/usr/bin/node", "--enable-source-maps\x00/usr/lib/node_modules/@github/copilot/index.js"},
		{"/usr/bin/node", "--require\x00/preload.js\x00/usr/lib/node_modules/@github/copilot/index.js"},
		{"/usr/bin/node", "/usr/lib/node_modules/@google/gemini-cli/dist/index.js"},
		{"/usr/bin/node", "/usr/lib/node_modules/@github/copilot/index.js"},
		{"/usr/bin/node", "/home/a/.fleet/code-server/1.0/out/node/entry.js"},
		{"/home/a/.vscode-server-example/app", ""},
		{"/usr/bin/node", "--no-warnings\x00-r\x00/home/a/.vscode-server/preload.js\x00/workspace/app.js"},
	} {
		pid := strconv.Itoa(100 + i)
		process(pid, "mnt:[1]", p.exe, 600+i)
		put(pid+"/cmdline", p.exe+"\x00"+p.script+"\x00--secret\x00/.vscode-server/private", false)
		sockets[fmt.Sprintf("socket:[%d]", 600+i)] = listener{port: uint32(8000 + i)}
	}
	apps := listeningProcesses(t.Context(), root, sockets)
	if len(apps.Nodes) != 2 || apps.Nodes[0].Name != "app" || apps.Nodes[1].Name != "node" {
		t.Errorf("expected only the user's app and node, got %v", apps.Nodes)
	}
}
