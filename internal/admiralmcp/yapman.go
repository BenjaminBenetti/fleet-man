package admiralmcp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/admiralskill"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/yapman"
)

const yapConfigFile = "fleet.json"

func ensureYapMan(dir, url, token string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	file, current, err := yapServer(dir, url, token)
	if err != nil || current {
		return err
	}
	if file != "" && file != yapConfigFile {
		return nil // a registration in another file belongs to the user
	}
	return ensureEntry(filepath.Join(dir, yapConfigFile), func(c *config) (map[string]any, error) {
		previous, err := decodeObject(c.servers[serverKey])
		if err != nil {
			return nil, err
		}
		// Recheck after a concurrent edit. Retain Pi's tool permissions
		// including their order when the daemon's port or token changes.
		if string(previous["enabled"]) == "false" {
			return nil, errDisabledYapServer
		}
		want := serverEntry(url, token)
		for _, key := range []string{"enabled", "exposure", "toolExposure", "description", "timeout", "protocol"} {
			if value, ok := previous[key]; ok {
				want[key] = value
			}
		}
		return want, nil
	})
}

var (
	errDuplicateYapServer = errors.New("multiple Yap Man files define the fleet MCP server")
	errDisabledYapServer  = errors.New("the fleet MCP server is disabled in Yap Man")
)

// Yap Man's pi.Home.ConnectServers combines ~/yap/mcp/*.json and rejects
// duplicate server names. Find the file defining fleet, if any, skipping
// broken files just as Yap Man does. A broken fleet.json will still fail the
// ordinary read-before-merge check.
func yapServer(dir, url, token string) (file string, current bool, err error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", false, err
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") || f.IsDir() {
			continue
		}
		c, err := readConfig(filepath.Join(dir, f.Name()))
		if err != nil {
			continue
		}
		if _, ok := c.servers[serverKey]; !ok {
			continue
		}
		if file != "" {
			return "", false, errDuplicateYapServer
		}
		file = f.Name()
		entry := c.fleetEntry()
		// Respect a user who disabled the server in Pi's configuration.
		if entry["enabled"] == false {
			return file, false, errDisabledYapServer
		}
		// Pi accepts an HTTP URL without an explicit transport type.
		headers, _ := entry["headers"].(map[string]any)
		kind := entry["type"]
		current = c.private() && entry["command"] == nil &&
			(kind == nil || kind == "http" || kind == "streamable-http") &&
			entry["url"] == url && headers["Authorization"] == "Bearer "+token
	}
	return file, current, nil
}

// YapManStatus describes the configuration the thinking agent will pick up
// next time computer control starts. Never send configuration data or errors
// containing it to a renderer.
type YapManStatus struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// CheckYapMan only reads this machine's files. Recheck both parts of the
// install, since the daemon can change ports or the user can edit the files.
func CheckYapMan() YapManStatus {
	home, err := os.UserHomeDir()
	if err != nil {
		return YapManStatus{"unavailable", "Cannot find the home directory"}
	}
	dirs, ok := yapman.Detect(home)
	if !ok {
		return YapManStatus{"not detected", "Fleet Admiral and MCP install automatically for Yap Man"}
	}
	if fleetclient.IsRemote() {
		return YapManStatus{"local only", "Automatic MCP setup requires a local Fleet daemon"}
	}
	if !admiralskill.InstalledIn(dirs.Skills) {
		return YapManStatus{"not connected", "Relaunch Fleet to install Fleet Admiral in ~/yap/skills"}
	}
	url, token, err := localMCPEndpoint()
	if err != nil {
		return YapManStatus{"not connected", "Local Fleet MCP endpoint unavailable"}
	}
	file, current, err := yapServer(dirs.MCP, url, token)
	switch {
	case errors.Is(err, errDuplicateYapServer):
		return YapManStatus{"not connected", "Multiple files in ~/yap/mcp define the fleet server"}
	case errors.Is(err, errDisabledYapServer):
		return YapManStatus{"not connected", "The fleet server is disabled in ~/yap/mcp"}
	case current:
		return YapManStatus{"connected", "Fleet Admiral and local MCP load when computer control starts"}
	case file != "" && file != yapConfigFile:
		return YapManStatus{"not connected", "Another file in ~/yap/mcp defines the fleet server"}
	default:
		return YapManStatus{"not connected", "Check ~/yap/mcp/fleet.json and relaunch Fleet"}
	}
}
