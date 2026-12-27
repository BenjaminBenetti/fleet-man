package admiralmcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/admiralskill"
)

func writeYapFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkYapState(t *testing.T, want string) {
	t.Helper()
	got := CheckYapMan()
	if got.State != want {
		t.Errorf("Yap Man status = %+v, want %q", got, want)
	}
}

func TestYapManInstallAndStatus(t *testing.T) {
	home := withHome(t)
	checkYapState(t, "not detected")
	private := filepath.Join(home, ".local", "share", "yap-man", "agent", "mcp.json")
	writeYapFile(t, private, "managed by Yap Man")
	checkYapState(t, "not connected")
	if _, err := os.Stat(filepath.Join(home, "yap")); !errors.Is(err, os.ErrNotExist) {
		t.Error("checking status created ~/yap")
	}
	if err := admiralskill.EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "yap", "mcp")
	path := filepath.Join(dir, "fleet.json")
	if err := EnsureInstalled(); !errors.Is(err, ErrNotReady) {
		t.Errorf("missing endpoint: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("created an MCP entry before the endpoint was ready")
	}
	checkYapState(t, "not connected")

	publishEndpoint(t, home, "6013\n", "first-token\n")
	if err := EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	checkYapState(t, "connected")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected a private file: %v, %v", info, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	entry := fleetEntry(t, config)
	headers, _ := entry["headers"].(map[string]any)
	if entry["type"] != "http" || entry["url"] != "http://127.0.0.1:6013" || headers["Authorization"] != "Bearer first-token" {
		t.Fatal("wrong HTTP server entry for Yap Man")
	}
	if got, err := os.ReadFile(private); err != nil || string(got) != "managed by Yap Man" {
		t.Error("modified Yap Man's private Pi configuration")
	}

	old := time.Unix(12345, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(old) {
		t.Error("rewrote an unchanged entry")
	}
	// Even when the endpoint matches, a permissive copy of the token needs repair.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	checkYapState(t, "not connected")
	if err := EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("did not restore private permissions: %v, %v", info, err)
	}
	for _, endpoint := range [][2]string{{"6014", "first-token"}, {"6014", "new-token"}} {
		publishEndpoint(t, home, endpoint[0], endpoint[1])
		checkYapState(t, "not connected")
		if err := EnsureInstalled(); err != nil {
			t.Fatal(err)
		}
		checkYapState(t, "connected")
	}
	if err := os.Remove(filepath.Join(home, "yap", "skills", "fleet-admiral", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	checkYapState(t, "not connected")
}

func TestYapManConfigIsolation(t *testing.T) {
	home := withHome(t)
	publishEndpoint(t, home, "6012", "token")
	dir := filepath.Join(home, "yap", "mcp")
	path := filepath.Join(dir, "fleet.json")
	const broken = `{"mcpServers":`
	const other = `{"mcpServers":{"tickets":{"command":"tickets"}}}`
	writeYapFile(t, path, broken)
	writeYapFile(t, filepath.Join(dir, "tickets.json"), other)
	if err := EnsureInstalled(); err == nil {
		t.Error("expected an error for malformed fleet.json")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != broken {
		t.Error("damaged malformed fleet.json")
	}
	fleetEntry(t, readConfigTree(t, home))

	writeYapFile(t, filepath.Join(home, ".claude.json"), broken)
	writeYapFile(t, path, `{"mcpServers":{"other":{"command":"cmd"}},"keep":9007199254740993}`)
	if err := EnsureInstalled(); err == nil {
		t.Error("expected an error for malformed .claude.json")
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "9007199254740993") || !strings.Contains(string(data), `"other"`) || !strings.Contains(string(data), `"fleet"`) {
		t.Error("could not merge the Yap Man config independently of Claude")
	}
	if got, err := os.ReadFile(filepath.Join(dir, "tickets.json")); err != nil || string(got) != other {
		t.Error("changed another MCP server's file")
	}
}

func TestYapManManualRegistration(t *testing.T) {
	home := withHome(t)
	publishEndpoint(t, home, "6012", "token")
	dir := filepath.Join(home, "yap", "mcp")
	path := filepath.Join(dir, "other.json")
	const manual = `{"mcpServers":{"fleet":{"command":"wrapper"}}}`
	writeYapFile(t, path, manual)
	if err := admiralskill.EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	if err := EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != manual {
		t.Error("modified a user-managed registration")
	}
	if _, err := os.Stat(filepath.Join(dir, "fleet.json")); !errors.Is(err, os.ErrNotExist) {
		t.Error("registered a duplicate fleet server")
	}
	checkYapState(t, "not connected")

	// The HTTP form in Yap Man's README omits the optional type.
	const compatible = `{"mcpServers":{"fleet":{"url":"http://127.0.0.1:6012","headers":{"Authorization":"Bearer token"}}}}`
	writeYapFile(t, path, compatible)
	writeYapFile(t, filepath.Join(dir, "ignored.txt"), manual)
	writeYapFile(t, filepath.Join(dir, "broken.json"), "{")
	checkYapState(t, "connected")
	writeYapFile(t, filepath.Join(dir, "fleet.json"), compatible)
	if err := EnsureInstalled(); !errors.Is(err, errDuplicateYapServer) {
		t.Errorf("duplicate server: %v", err)
	}
	checkYapState(t, "not connected")
}

func TestYapManLeavesDisabledServerAlone(t *testing.T) {
	home := withHome(t)
	publishEndpoint(t, home, "6012", "token")
	path := filepath.Join(home, "yap", "mcp", "fleet.json")
	const disabled = `{"mcpServers":{"fleet":{"enabled":false}}}`
	writeYapFile(t, path, disabled)
	if err := EnsureInstalled(); !errors.Is(err, errDisabledYapServer) {
		t.Errorf("disabled server: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != disabled {
		t.Error("overwrote disabled server")
	}
}

func TestYapManRefreshKeepsToolExposure(t *testing.T) {
	home := withHome(t)
	publishEndpoint(t, home, "6013", "new-token")
	path := filepath.Join(home, "yap", "mcp", "fleet.json")
	// The first matching wildcard wins in Pi. Sorting these keys would
	// expose tools that the user explicitly hid.
	const rules = `{"fleet_exec*":"hidden","*":"direct"}`
	writeYapFile(t, path, `{"mcpServers":{
		"other":{"command":"other","toolExposure":`+rules+`},
		"fleet":{"url":"http://127.0.0.1:6012","headers":{"Authorization":"Bearer old-token"},
		         "exposure":"hidden","toolExposure":`+rules+`}}}`)
	if err := EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		t.Fatal(err)
	}
	got := compact.String()
	if !strings.Contains(got, `"exposure":"hidden"`) || strings.Count(got, rules) != 2 {
		t.Error("lost or reordered Pi tool permissions during refresh")
	}
	if !strings.Contains(got, "http://127.0.0.1:6013") || !strings.Contains(got, "Bearer new-token") {
		t.Error("failed to refresh the Fleet MCP endpoint")
	}
}

func TestYapManSkipsRemoteMCP(t *testing.T) {
	for _, env := range []string{"FLEET_GATEWAY", "FLEET_SERVER", "FLEET_SSH"} {
		t.Run(env, func(t *testing.T) {
			home := withHome(t)
			publishEndpoint(t, home, "6012", "local-token")
			t.Setenv(env, "remote")
			if err := os.MkdirAll(filepath.Join(home, "yap", "skills"), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := EnsureInstalledEventually(time.Second); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(home, "yap", "mcp")); !errors.Is(err, os.ErrNotExist) {
				t.Error("created a local registration while remote")
			}
			checkYapState(t, "local only")
		})
	}
}
