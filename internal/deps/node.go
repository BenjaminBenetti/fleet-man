package deps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// minNode is the oldest Node.js the devcontainer CLI runs on: engines.node
// of @devcontainers/cli.
const minNode = "22.12.0"

// The Node.js release Install puts in /usr/local when this machine has none
// the devcontainer CLI runs on. The checksums are the release's own
// (SHASUMS256.txt); bump the three together.
const nodeVersion = "v26.15.0"

var nodeSHA256 = map[string]string{
	"amd64": "a531f5c08156828506cb0db029ef0ed4c4411482a2961763bcb1408ff2dbc0c0",
	"arm64": "7fee839b2ac4e5f1ed4cf56c2e484b317e9ca8e06b7829fa10ba465a98251e67",
}

// nodeDist is where the release is fetched from; a seam for tests.
var nodeDist = "https://nodejs.org/dist"

// nodeArch is the release's name for a GOARCH.
func nodeArch(goarch string) (string, bool) {
	switch goarch {
	case "amd64":
		return "x64", true
	case "arm64":
		return "arm64", true
	}
	return "", false
}

// nodeRelease names the pinned release's tarball for goarch: its top
// folder, which the tarball is unpacked without, and its URL.
func nodeRelease(goarch string) (folder, url string, ok bool) {
	arch, ok := nodeArch(goarch)
	if !ok {
		return "", "", false
	}
	folder = fmt.Sprintf("node-%s-linux-%s", nodeVersion, arch)
	return folder, fmt.Sprintf("%s/%s/%s.tar.gz", nodeDist, nodeVersion, folder), true
}

// versionAtLeast compares dotted versions, ignoring a leading v and anything
// after a "-": versionAtLeast("v22.12.1", "22.12.0") is true.
func versionAtLeast(have, want string) bool {
	parse := func(v string) []int {
		v, _, _ = strings.Cut(strings.TrimPrefix(strings.TrimSpace(v), "v"), "-")
		var out []int
		for p := range strings.SplitSeq(v, ".") {
			n, err := strconv.Atoi(p)
			if err != nil {
				return nil
			}
			out = append(out, n)
		}
		return out
	}
	h, w := parse(have), parse(want)
	if h == nil || w == nil {
		return false
	}
	for i := range w {
		got := 0
		if i < len(h) {
			got = h[i]
		}
		if got != w[i] {
			return got > w[i]
		}
	}
	return true
}

// nodeState is the Node.js this machine has for `npm install -g`.
type nodeState struct {
	npm string // npm's path, when node is new enough; else ""
	// userPrefix: npm's global prefix is this user's (nvm, fnm, a
	// prefix in the home), so the install needs no root.
	userPrefix bool
}

func detectNode(ctx context.Context) nodeState {
	node, err := lookPath("node")
	if err != nil {
		return nodeState{}
	}
	npm, err := lookPath("npm")
	if err != nil {
		return nodeState{}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "--version").Output()
	if err != nil || !versionAtLeast(string(out), minNode) {
		return nodeState{}
	}
	st := nodeState{npm: npm}
	if out, err := exec.CommandContext(ctx, npm, "prefix", "-g").Output(); err == nil {
		st.userPrefix = writable(filepath.Join(strings.TrimSpace(string(out)), "lib", "node_modules"))
	}
	return st
}

// writable reports whether this user can make files in dir.
func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".fleet-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// fetchNode downloads the pinned release into dir and checks it against its
// checksum; it returns the tarball's path.
func fetchNode(ctx context.Context, dir, goarch string, out io.Writer) (string, error) {
	folder, url, ok := nodeRelease(goarch)
	if !ok {
		return "", fmt.Errorf("Node.js has no Linux release for %s", goarch)
	}
	fmt.Fprintf(out, "Downloading Node.js %s from nodejs.org…\n", nodeVersion)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download Node.js: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download Node.js: %s from %s", resp.Status, url)
	}
	path := filepath.Join(dir, folder+".tar.gz")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, sum), resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("download Node.js: %w", err)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != nodeSHA256[goarch] {
		_ = os.Remove(path)
		return "", fmt.Errorf("Node.js download doesn't match its checksum (got %s)", got)
	}
	fmt.Fprintf(out, "Checked against its SHA-256.\n")
	return path, nil
}
