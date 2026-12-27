// Package admiralmcp registers the local fleet MCP server in the user's
// Claude Code configuration (~/.claude.json) and, when detected, Yap Man
// (~/yap/mcp/fleet.json) on client startup. The companion package
// internal/admiralskill teaches agents how to use these tools.
//
// Only mcpServers.fleet is replaced. Keeping the other values as raw JSON
// preserves large integers in Claude Code's state file and order-sensitive
// tool permissions in Pi. A file that fails to parse is left alone.
//
// Writes are atomic. Just before renaming the temporary file over the
// symlink-resolved target, check whether another writer changed the file
// and redo the merge if so. Claude Code honors no locking protocol, so
// the residual read-to-rename race cannot be closed entirely.
//
// Like the skill install this is idempotent and cheap: when the existing
// entry already matches the live endpoint nothing is written. The endpoint
// (loopback URL + bearer token) comes from the ~/.fleet/mcp.port and
// mcp.token discovery files the daemon publishes when its MCP listener binds;
// until the daemon is up those don't exist, reported as ErrNotReady so a
// caller can retry instead of failing.
package admiralmcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
	"github.com/BenjaminBenetti/fleet-man/internal/yapman"
)

// ===========================================
// Constants
// ===========================================

// serverKey is the name the fleet MCP server is registered under in
// mcpServers. It is also the tool-name prefix Claude Code derives
// (mcp__fleet__fleet_list, ...), and must stay in sync with the server names
// used in the SKILL.md and the settings-page snippets.
const serverKey = "fleet"

// configFile is Claude Code's user-scope state file (in the user's home
// directory) — the documented location for user-scope (all-projects) MCP
// servers, under its top-level "mcpServers" key.
const configFile = ".claude.json"

// mcpServersKey is the top-level key both clients use for MCP servers.
const mcpServersKey = "mcpServers"

// retryInterval paces EnsureInstalledEventually's polling for the daemon's
// endpoint files. The cold-start gap is daemon spawn + MCP bind — usually
// well under a second — so a sub-second cadence resolves the common case on
// the first or second probe without busy-spinning the slow ones.
const retryInterval = 500 * time.Millisecond

// mergeAttempts bounds the redo loop when the optimistic recheck detects a
// concurrent ~/.claude.json writer. More than one collision in a row is
// already vanishingly rare; on exhaustion the install is abandoned for this
// startup (it self-heals on the next one).
const mergeAttempts = 3

// mergeRetryDelay spaces the redo attempts so a burst of writes from a live
// Claude Code session can settle.
const mergeRetryDelay = 50 * time.Millisecond

// ===========================================
// Errors
// ===========================================

// ErrNotReady reports that the daemon's MCP endpoint discovery files
// (~/.fleet/mcp.port, mcp.token) are not readable yet — normally just "the
// daemon hasn't bound its MCP listener yet" during a cold start. Retryable,
// unlike every other error this package returns.
var ErrNotReady = errors.New("fleet MCP endpoint not published yet")

// errConcurrentChange reports that the config changed between read and
// rename; the merge must be redone from the fresh content.
var errConcurrentChange = errors.New("MCP config changed during merge")

// ===========================================
// Public API
// ===========================================

// EnsureInstalled registers the local endpoint with each client independently.
// It returns ErrNotReady while the daemon hasn't published its endpoint files.
func EnsureInstalled() error {
	if fleetclient.IsRemote() {
		return nil
	}
	url, token, err := localMCPEndpoint()
	if err != nil {
		return err
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	err = ensureEntry(filepath.Join(home, configFile), func(c *config) (map[string]any, error) {
		want := serverEntry(url, token)
		if c.private() && reflect.DeepEqual(c.fleetEntry(), want) {
			return nil, nil
		}
		return want, nil
	})
	if dirs, ok := yapman.Detect(home); ok {
		err = errors.Join(err, ensureYapMan(dirs.MCP, url, token))
	}
	return err
}

// An update returns the desired fleet entry, or nil if no write is needed.
// Recompute it from the latest config on each merge attempt.
type updateEntry func(*config) (map[string]any, error)

func ensureEntry(path string, update updateEntry) error {
	// ~/.claude.json may be a symlink (fleet's own Claude-config mount in
	// instances, dotfile managers). Operate on the real target so the
	// temp+rename write replaces the file behind the link instead of severing
	// the link — and so the temp file lands on the target's filesystem,
	// keeping the rename atomic.
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	for attempt := 1; ; attempt++ {
		err := mergeEntry(path, update)
		if !errors.Is(err, errConcurrentChange) || attempt == mergeAttempts {
			return err
		}
		time.Sleep(mergeRetryDelay)
	}
}

// EnsureInstalledEventually retries EnsureInstalled until it succeeds, hits a
// non-retryable error, or wait elapses, returning the last result (callers
// that just want best-effort — the TUI — ignore it). It exists for the TUI's
// cold-start race: launching the TUI auto-spawns the daemon, and the endpoint
// files only appear once the daemon's MCP listener binds.
//
// When the client is pointed at a remote daemon (gateway, SSH or TCP)
// it does nothing: the local discovery files — if they exist at all —
// describe a daemon the user isn't talking to. The remote MCP URL is surfaced
// on the TUI settings page for manual configuration instead.
func EnsureInstalledEventually(wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := EnsureInstalled()
		if err == nil || !errors.Is(err, ErrNotReady) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(retryInterval)
	}
}

// ===========================================
// Endpoint discovery
// ===========================================

// localMCPEndpoint reads the loopback MCP URL and bearer token from the
// daemon's discovery files. Missing (or still-empty) files mean the daemon's
// MCP listener isn't up yet → ErrNotReady; present-but-garbled content is a
// real error.
func localMCPEndpoint() (url, token string, err error) {
	portRaw, err := os.ReadFile(fleetpaths.McpPortPath())
	if errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("%w (%s)", ErrNotReady, fleetpaths.McpPortPath())
	}
	if err != nil {
		// Anything but absence (permission denied, I/O error) is not "the
		// daemon isn't up yet" — fail fast instead of retrying it away.
		return "", "", err
	}
	portStr := strings.TrimSpace(string(portRaw))
	if portStr == "" {
		// The daemon's plain WriteFile truncates before it writes, so a reader
		// can catch the file empty mid-write; that's "not yet", not garbage.
		return "", "", fmt.Errorf("%w (empty %s)", ErrNotReady, fleetpaths.McpPortPath())
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", "", fmt.Errorf("invalid MCP port in %s: %q", fleetpaths.McpPortPath(), portStr)
	}

	tokenRaw, err := os.ReadFile(fleetpaths.McpTokenPath())
	if errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("%w (%s)", ErrNotReady, fleetpaths.McpTokenPath())
	}
	if err != nil {
		return "", "", err
	}
	token = strings.TrimSpace(string(tokenRaw))
	if token == "" {
		return "", "", fmt.Errorf("%w (empty %s)", ErrNotReady, fleetpaths.McpTokenPath())
	}

	return fmt.Sprintf("http://127.0.0.1:%d", port), token, nil
}

// serverEntry is the mcpServers value for the fleet server: a Streamable HTTP
// endpoint plus the bearer token the daemon requires. Literal values (not
// ${FLEET_MCP_URL} references) on purpose: env expansion only helps when the
// shell that launched Claude Code sourced ~/.fleet/mcp.env, which bash gets
// via the .bashrc wire-in but zsh/fish/GUI launches do not. Literals work
// everywhere, and staleness is a non-issue because every TUI startup re-syncs
// this entry against the live discovery files.
func serverEntry(url, token string) map[string]any {
	return map[string]any{
		"type": "http",
		"url":  url,
		"headers": map[string]any{
			"Authorization": "Bearer " + token,
		},
	}
}

// ===========================================
// Config merge
// ===========================================

// mergeEntry performs one read-merge-write cycle against the (symlink
// resolved) config path. It returns errConcurrentChange when the file changed
// underneath the merge, and nil without writing when the entry is already
// current.
func mergeEntry(path string, update updateEntry) error {
	c, err := readConfig(path)
	if err != nil {
		return err
	}
	entry, err := update(c)
	if err != nil || entry == nil {
		return err
	}
	c.servers[serverKey], err = json.Marshal(entry)
	if err != nil {
		return err
	}
	c.root[mcpServersKey], err = json.Marshal(c.servers)
	if err != nil {
		return err
	}
	return c.write(path)
}

// ===========================================
// Config file I/O
// ===========================================

// Keep values outside the entry we're replacing as raw JSON. Decoding them
// into Go maps would sort the keys in Pi's first-match toolExposure rules.
type config struct {
	root, servers map[string]json.RawMessage
	snapshot      []byte
	mode          os.FileMode
}

func (c *config) private() bool { return c.mode&0o077 == 0 }

// A missing or non-object entry never matches a live HTTP endpoint.
func (c *config) fleetEntry() map[string]any {
	var entry map[string]any
	_ = json.Unmarshal(c.servers[serverKey], &entry)
	return entry
}

// Missing, blank and null values all represent an empty configuration.
func decodeObject(raw []byte) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if len(bytes.TrimSpace(raw)) != 0 {
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, err
		}
	}
	if obj == nil {
		obj = make(map[string]json.RawMessage)
	}
	return obj, nil
}

// readConfig keeps the original bytes for the pre-rename check. Reject
// malformed documents and non-object server lists to avoid overwriting data.
func readConfig(path string) (*config, error) {
	c := &config{mode: 0o600}
	info, err := os.Stat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", path)
		}
		c.mode = info.Mode().Perm()
		c.snapshot, err = os.ReadFile(path)
		if err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	c.root, err = decodeObject(c.snapshot)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	c.servers, err = decodeObject(c.root[mcpServersKey])
	if err != nil {
		return nil, fmt.Errorf("%s: %q is not an object", path, mcpServersKey)
	}
	return c, nil
}

// write atomically replaces path with the merged document. If the original
// has changed, ask the caller to merge against the fresh content.
func (c *config) write(path string) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(c.root); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".fleet-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	// Best-effort cleanup on any failure below; a no-op after the rename.
	defer os.Remove(tmpPath)

	// The file carries a bearer token. Retain only the owner's permission bits.
	if err := tmp.Chmod(c.mode &^ 0o077); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	cur, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cur = nil
	} else if err != nil {
		return err
	}
	if !bytes.Equal(cur, c.snapshot) {
		return errConcurrentChange
	}
	return os.Rename(tmpPath, path)
}
