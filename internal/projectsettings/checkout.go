package projectsettings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/safefs"
)

const receiptPrefix = ".git/fleet-project-settings-"

type receipt struct {
	Common
	Binding string `json:",omitempty"` // provisional scope before the first acknowledgement
	Head    string
	Root    string
}

type checkout struct {
	tree         *safefs.Root
	rootDir      string
	launchPrefix string
	marker       string
	last         receipt
	parent       fs.FileInfo
	info         fs.FileInfo
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = LimitOutput(&out, MaxDocument)
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

func read(root *safefs.Root, name string, max int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadBounded(f, max)
}

func markerFor(prefix string) string { return receiptPrefix + Hash([]byte(prefix)) + ".json" }

func openCheckout(ctx context.Context, dir string, mounts mountPoints) (*checkout, error) {
	root, err := checkoutRoot(dir, mounts)
	if err != nil {
		return nil, err
	}
	top := root.Name()
	reported, err := git(ctx, dir, "rev-parse", "--show-toplevel", "--absolute-git-dir")
	if err != nil || reported != top+"\n"+filepath.Join(top, ".git") {
		root.Close()
		return nil, ErrScope
	}
	rel, err := filepath.Rel(top, dir)
	if err != nil || !filepath.IsLocal(rel) || strings.ContainsAny(rel, "\r\n*?[\\") {
		root.Close()
		return nil, ErrScope
	}
	c := &checkout{tree: root, rootDir: top, launchPrefix: rel, marker: markerFor(".")}
	b, err := read(root, c.marker, 2048)
	if err == nil {
		if json.Unmarshal(b, &c.last) != nil || !c.last.valid() {
			err = ErrScope
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		root.Close()
		return nil, ErrScope
	}
	return c, nil
}

func (r receipt) valid() bool {
	if r.Binding != "" {
		return ValidHash(r.Binding) && r.Common == (Common{})
	}
	return ValidHash(r.Scope) && ValidHash(r.Digest)
}

// Claim one scope before sending root bytes to the daemon. Different scopes
// have different daemon locks and could otherwise both publish the same file.
// A checkout whose scope changed claims the new one in place.
func (c *checkout) bind(scope string, rebind bool) error {
	if c.last.Scope != "" || c.last.Binding != "" {
		return nil
	}
	if rebind {
		b, err := json.Marshal(receipt{Binding: scope})
		if err != nil {
			return ErrIgnore
		}
		if _, err := c.tree.WriteFile(c.marker, bytes.NewReader(b), 0600); err != nil {
			return ErrIgnore
		}
		return nil
	}
	f, err := c.tree.OpenFile(c.marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, fs.ErrExist) {
		return ErrChanged
	}
	if err != nil {
		return ErrIgnore
	}
	err = json.NewEncoder(f).Encode(receipt{Binding: scope})
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return ErrIgnore
	}
	return nil
}

func (c *checkout) scope(ctx context.Context, project string) (string, error) {
	head, err := git(ctx, c.rootDir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", ErrScope
	}
	if c.last.Head != head || c.last.Root == "" {
		shallow, err := git(ctx, c.rootDir, "rev-parse", "--is-shallow-repository")
		if err != nil || shallow != "false" {
			return "", ErrScope
		}
		root, err := git(ctx, c.rootDir, "--no-replace-objects", "rev-list", "--first-parent", "--max-parents=0", "HEAD")
		if err != nil || (len(root) != 40 && len(root) != 64) {
			return "", ErrScope
		}
		c.last.Head, c.last.Root = head, root
	}
	// The project, its first commit and the configured workspace: every
	// checkout of the fleet shares its settings, whatever branch it is on.
	parts := []string{project, c.last.Root, c.launchPrefix}
	if c.launchPrefix != "." {
		// Older revisions for this launch path describe the nested leaf.
		parts = append(parts, "git-root-local")
	}
	return Hash([]byte(strings.Join(parts, "\x00"))), nil
}

func protect(ctx context.Context, dir string) error {
	// Check both the index and HEAD, including staged removal of a tracked
	// leaf or parent. Neighbouring tracked settings and hooks are welcome.
	idx, err := git(ctx, dir, "ls-files", "-z", "--", ".claude")
	if err != nil {
		return ErrPath
	}
	targets := []string{leaf, ".claude/.fleet-settings-swap"}
	for _, p := range strings.Split(idx, "\x00") {
		if p == ".claude" || p == targets[0] || p == targets[1] {
			return ErrPath
		}
	}
	parent, err := git(ctx, dir, "ls-tree", "HEAD", "--", ".claude")
	if err != nil || (parent != "" && !strings.HasPrefix(parent, "040000 tree ")) {
		return ErrPath
	}
	tracked, err := git(ctx, dir, "ls-tree", "-z", "HEAD", "--", targets[0], targets[1])
	if err != nil || tracked != "" {
		return ErrPath
	}
	return nil
}

func (c *checkout) exclude(ctx context.Context) error {
	for _, target := range []string{leaf, ".claude/.fleet-settings-swap"} {
		_, err := git(ctx, c.rootDir, "check-ignore", "--quiet", "--", target)
		if err == nil {
			continue
		}
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 1 {
			return ErrIgnore
		}
		rule := "/" + target
		exclude := ".git/info/exclude"
		b, err := read(c.tree, exclude, MaxDocument)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return ErrIgnore
		}
		if !bytes.Contains([]byte("\n"+string(b)+"\n"), []byte("\n"+rule+"\n")) {
			if err := c.tree.MkdirAll(".git/info", 0700); err != nil {
				return ErrIgnore
			}
			f, err := c.tree.OpenFile(exclude, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				return ErrIgnore
			}
			info, err := f.Stat()
			if err != nil || info.Sys().(*syscall.Stat_t).Nlink != 1 {
				f.Close()
				return ErrIgnore
			}
			_, err = f.WriteString("\n" + rule + "\n")
			cerr := f.Close()
			if err != nil || cerr != nil {
				return ErrIgnore
			}
		}
		if _, err := git(ctx, c.rootDir, "check-ignore", "--quiet", "--", target); err != nil {
			return ErrIgnore
		}
	}
	return nil
}

// Bind the validated inode to the read. A simultaneous in-place save or a
// rename is observed on a later pass; neither can redirect the read.
func checkoutDocument(tree *safefs.Root, name string, expected fs.FileInfo) ([]byte, error) {
	f, err := tree.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return nil, ErrPath
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, expected) {
		return nil, ErrChanged
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || st.Nlink != 1 {
		return nil, ErrPath
	}
	data, err := ReadBounded(f, MaxDocument)
	if err != nil || !ValidDocument(data) {
		return nil, ErrJSON
	}
	after, err := tree.Lstat(name)
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return nil, ErrChanged
	}
	return data, nil
}

// Modern Claude can still read an older launch-local file alongside the
// root file. Even an empty legacy link can change through its shared backing.
func (c *checkout) checkOldLocation(ctx context.Context) error {
	if c.launchPrefix == "." {
		return nil
	}
	if err := protect(ctx, filepath.Join(c.rootDir, c.launchPrefix)); err != nil {
		return err
	}
	marker := markerFor(c.launchPrefix)
	for _, name := range []string{filepath.Join(c.launchPrefix, leaf), filepath.Join(c.launchPrefix, ".claude/.fleet-settings-swap"), marker, marker + ".pending", marker + ".reviewed"} {
		if _, err := c.tree.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			return ErrLocation
		}
	}
	return nil
}

func (c *checkout) inspect(ctx context.Context, project, legacy string) (Snapshot, error) {
	s := Snapshot{Common: c.last.Common, Data: []byte("{}")}
	var err error
	previousHead := c.last.Head
	s.Scope, err = c.scope(ctx, project)
	if err != nil {
		return s, ErrScope
	}
	// A new scope (a new workspace folder, or rewritten history, say): the
	// checkout meets it as a first contact, and what it has joins it.
	rebind := c.last.Scope != "" && c.last.Scope != s.Scope || c.last.Binding != "" && c.last.Binding != s.Scope
	if rebind {
		c.last.Common, c.last.Binding = Common{}, ""
		s.Common = Common{}
	}
	s.Refresh = previousHead != c.last.Head
	if err := c.checkOldLocation(ctx); err != nil {
		return s, err
	}
	if err := protect(ctx, c.rootDir); err != nil {
		return s, err
	}
	if err := c.tree.MkdirAll(".claude", 0700); err != nil {
		return s, ErrPath
	}
	c.parent, err = c.tree.Lstat(".claude")
	if err != nil || !ownedDir(c.parent) {
		return s, ErrPath
	}
	if syscall.Access(filepath.Join(c.rootDir, ".claude"), 3) != nil {
		return s, ErrIgnore
	}
	if err := c.recoverSwap(); err != nil {
		return s, err
	}
	c.info, err = c.tree.Lstat(leaf)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.Kind = "missing"
	case err != nil:
		return s, ErrPath
	case c.info.Mode()&os.ModeSymlink != 0:
		link, err := c.tree.Readlink(leaf)
		if err != nil || link != legacy || c.last.Scope != "" || int(c.info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
			return s, ErrPath
		}
		s.Kind = "legacy"
	case c.info.Mode().IsRegular():
		s.Kind = "regular"
		s.Data, err = checkoutDocument(c.tree, leaf, c.info)
		if err != nil {
			return s, err
		}
	default:
		return s, ErrPath
	}
	if c.last.Scope == "" {
		// First contact: the fleet's old shared file joins the project.
		// Only a link to it needs it: a checkout without one goes on.
		b, err := readLegacy(legacy)
		if err != nil && s.Kind == "legacy" {
			return s, ErrLegacy
		}
		if err == nil && s.Kind == "legacy" && len(b) > 0 {
			s.Data = b
		}
		if err == nil && len(b) > 0 && !emptyObject(b) {
			s.Legacy = b
		}
	}
	if err := c.exclude(ctx); err != nil {
		return s, err
	}
	return s, c.bind(s.Scope, rebind)
}

// readLegacy reads the fleet's old shared file, empty when there is none.
func readLegacy(legacy string) ([]byte, error) {
	root, err := safefs.Open("/", safefs.Options{})
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(strings.TrimPrefix(legacy, "/"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, ErrLegacy
	}
	b, err := ReadBounded(f, MaxDocument)
	if err != nil || len(b) > 0 && !ValidDocument(b) {
		return nil, ErrLegacy
	}
	return b, nil
}

// recoverSwap clears what an interrupted or raced install left: the swap
// then holds the daemon's data or a copy the checkout has since replaced.
// It is kept in the Git directory, by its digest, and sync goes on.
func (c *checkout) recoverSwap() error {
	const swap = ".claude/.fleet-settings-swap"
	info, err := c.tree.Lstat(swap)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return ErrPath
	}
	b, err := read(c.tree, swap, MaxDocument)
	if err != nil {
		return ErrPath
	}
	if _, err := c.tree.WriteFile(receiptPrefix+"swap-"+Hash(b)+".json", bytes.NewReader(b), 0600); err != nil {
		return ErrIgnore
	}
	if err := c.tree.Remove(swap); err != nil {
		return ErrPath
	}
	return nil
}

// Serve runs one inspection or compare-and-install. Errors crossing the wire
// come from a closed vocabulary; no settings or backend output is logged.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	dir, err := os.Getwd()
	if err != nil {
		return ErrPath
	}
	return serve(ctx, in, out, dir, LegacyFile, true)
}

// ServeCheckout processes one request inside the resolved workspace and mount layout.
func ServeCheckout(ctx context.Context, in io.Reader, out io.Writer, dir, legacy string) error {
	return serve(ctx, in, out, dir, legacy, false)
}

func serve(ctx context.Context, in io.Reader, out io.Writer, dir, legacy string, requireShare bool) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	mounts, err := readMountPoints()
	if err != nil || (requireShare && !mounts[filepath.Dir(LegacyFile)]) {
		return json.NewEncoder(out).Encode(Reply{Problem: ErrLegacy.Error()})
	}
	reply, err := process(ctx, in, dir, legacy, mounts)
	if err != nil {
		reply = Reply{Problem: err.Error()}
	}
	return json.NewEncoder(out).Encode(reply)
}

func process(ctx context.Context, in io.Reader, dir, legacy string, mounts mountPoints) (Reply, error) {
	var req Request
	b, err := ReadBounded(in, MaxMessage)
	if err != nil || json.Unmarshal(b, &req) != nil || !ValidHash(req.Project) {
		return Reply{}, ErrScope
	}
	c, err := openCheckout(ctx, dir, mounts)
	if err != nil {
		return Reply{}, err
	}
	defer c.tree.Close()
	s, err := c.inspect(ctx, req.Project, legacy)
	if err != nil {
		return Reply{}, err
	}
	if req.Expect == "" {
		return Reply{Snapshot: &s}, nil
	}
	if !ValidDocument(req.Data) || req.Expect != s.Fingerprint() {
		return Reply{}, ErrChanged
	}
	if s.Kind != "regular" || !bytes.Equal(req.Data, s.Data) {
		if err := install(c, s, req.Data); err != nil {
			return Reply{}, err
		}
	}
	c.last.Binding = ""
	c.last.Common = Common{s.Scope, req.Revision, Hash(req.Data)}
	b, err = json.Marshal(c.last)
	if err != nil {
		return Reply{}, ErrScope
	}
	if _, err = c.tree.WriteFile(c.marker, bytes.NewReader(b), 0600); err != nil {
		return Reply{}, ErrIgnore
	}
	return Reply{}, nil
}
