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
	Head string
	Root string
}

type checkout struct {
	tree   *safefs.Root
	dir    string
	prefix string
	marker string
	last   receipt
	parent fs.FileInfo
	info   fs.FileInfo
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

func openCheckout(ctx context.Context, dir string) (*checkout, error) {
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil || !filepath.IsAbs(top) {
		return nil, ErrScope
	}
	metadata, err := git(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil || metadata != filepath.Join(top, ".git") {
		return nil, ErrScope
	}
	rel, err := filepath.Rel(top, dir)
	if err != nil || !filepath.IsLocal(rel) || strings.ContainsAny(rel, "\r\n*?[\\") {
		return nil, ErrScope
	}
	root, err := safefs.Open(top, safefs.Options{})
	if err != nil {
		return nil, ErrScope
	}
	c := &checkout{tree: root, dir: dir, prefix: rel, marker: receiptPrefix + Hash([]byte(rel)) + ".json"}
	b, err := read(root, c.marker, 2048)
	if err == nil {
		if json.Unmarshal(b, &c.last) != nil || !ValidHash(c.last.Scope) || !ValidHash(c.last.Digest) {
			err = ErrScope
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		root.Close()
		return nil, ErrScope
	}
	return c, nil
}

func (c *checkout) scope(ctx context.Context, project string) (string, error) {
	head, err := git(ctx, c.dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", ErrScope
	}
	if c.last.Head != head || c.last.Root == "" {
		shallow, err := git(ctx, c.dir, "rev-parse", "--is-shallow-repository")
		if err != nil || shallow != "false" {
			return "", ErrScope
		}
		root, err := git(ctx, c.dir, "--no-replace-objects", "rev-list", "--first-parent", "--max-parents=0", "HEAD")
		if err != nil || (len(root) != 40 && len(root) != 64) {
			return "", ErrScope
		}
		c.last.Head, c.last.Root = head, root
	}
	// Include the effective declaration contents in every directory between
	// the configured workspace and the checkout root, including uncommitted edits.
	parts := []string{project, c.last.Root, c.prefix}
	for dir := c.prefix; ; dir = filepath.Dir(dir) {
		b, err := read(c.tree, filepath.Join(dir, ".mcp.json"), MaxDocument)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			parts = append(parts, "absent")
		case err != nil || !ValidDocument(b):
			return "", ErrScope
		default:
			parts = append(parts, Hash(b))
		}
		if dir == "." {
			break
		}
	}
	return Hash([]byte(strings.Join(parts, "\x00"))), nil
}

func (c *checkout) protect(ctx context.Context) error {
	// Check both the index and HEAD, including staged removal of a tracked
	// leaf or parent. Neighbouring tracked settings and hooks are welcome.
	idx, err := git(ctx, c.dir, "ls-files", "-z", "--", ".claude")
	if err != nil {
		return ErrPath
	}
	targets := []string{leaf, ".claude/.fleet-settings-swap"}
	for _, p := range strings.Split(idx, "\x00") {
		if p == ".claude" || p == targets[0] || p == targets[1] {
			return ErrPath
		}
	}
	parent, err := git(ctx, c.dir, "ls-tree", "HEAD", "--", ".claude")
	if err != nil || (parent != "" && !strings.HasPrefix(parent, "040000 tree ")) {
		return ErrPath
	}
	tracked, err := git(ctx, c.dir, "ls-tree", "-z", "HEAD", "--", targets[0], targets[1])
	if err != nil || tracked != "" {
		return ErrPath
	}
	return nil
}

func (c *checkout) exclude(ctx context.Context) error {
	for _, target := range []string{leaf, ".claude/.fleet-settings-swap"} {
		_, err := git(ctx, c.dir, "check-ignore", "--quiet", "--", target)
		if err == nil {
			continue
		}
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 1 {
			return ErrIgnore
		}
		rule := "/" + filepath.Join(c.prefix, target)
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
		if _, err := git(ctx, c.dir, "check-ignore", "--quiet", "--", target); err != nil {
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

func (c *checkout) inspect(ctx context.Context, project, legacy string) (Snapshot, error) {
	s := Snapshot{Common: c.last.Common, Data: []byte("{}")}
	var err error
	previousHead := c.last.Head
	s.Scope, err = c.scope(ctx, project)
	if err != nil || (c.last.Scope != "" && c.last.Scope != s.Scope) {
		return s, ErrScope
	}
	s.Refresh = previousHead != c.last.Head
	if err := c.protect(ctx); err != nil {
		return s, err
	}
	parent := filepath.Join(c.prefix, ".claude")
	if err := c.tree.MkdirAll(parent, 0700); err != nil {
		return s, ErrPath
	}
	c.parent, err = c.tree.Lstat(parent)
	if err != nil || !c.parent.IsDir() || syscall.Access(filepath.Join(c.dir, ".claude"), 3) != nil {
		return s, ErrIgnore
	}
	if _, err := c.tree.Lstat(filepath.Join(parent, ".fleet-settings-swap")); !errors.Is(err, fs.ErrNotExist) {
		return s, ErrConflict
	}
	name := filepath.Join(c.prefix, leaf)
	c.info, err = c.tree.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.Kind = "missing"
	case err != nil:
		return s, ErrPath
	case c.info.Mode()&os.ModeSymlink != 0:
		link, err := c.tree.Readlink(name)
		if err != nil || link != legacy || c.last.Scope != "" {
			return s, ErrPath
		}
		s.Kind = "legacy"
	case c.info.Mode().IsRegular():
		s.Kind = "regular"
		s.Data, err = checkoutDocument(c.tree, name, c.info)
		if err != nil {
			return s, err
		}
	default:
		return s, ErrPath
	}
	if c.last.Scope == "" {
		root, err := safefs.Open("/", safefs.Options{})
		if err != nil {
			return s, ErrLegacy
		}
		defer root.Close()
		f, err := root.Open(strings.TrimPrefix(legacy, "/"))
		if err != nil {
			return s, ErrLegacy
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return s, ErrLegacy
		}
		b, err := ReadBounded(f, MaxDocument)
		if err != nil {
			return s, ErrLegacy
		}
		if len(b) > 0 {
			if !ValidDocument(b) {
				return s, ErrLegacy
			}
			if !emptyObject(b) {
				s.LegacyDigest = Hash(b)
			}
			if s.Kind == "legacy" {
				s.Data = b
			}
		}
	}
	if s.LegacyDigest != "" && s.Kind == "regular" {
		s.Reviewed, err = c.legacyReview(s)
		if err != nil {
			return s, err
		}
	}
	if err := c.exclude(ctx); err != nil {
		return s, err
	}
	return s, nil
}

// Historical Fleet backings did not identify the declaration a choice was
// made against. Record a review token in private Git metadata. Renaming it
// to .reviewed selects the exact local bytes, old backing and project scope
// for import; a subsequent edit invalidates the selection.
func (c *checkout) legacyReview(s Snapshot) (bool, error) {
	token := []byte(Hash([]byte(s.Scope+s.LegacyDigest+Hash(s.Data))) + "\n")
	for _, suffix := range []string{".reviewed", ".pending"} {
		got, err := read(c.tree, c.marker+suffix, 128)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, ErrLegacy
		}
		if bytes.Equal(got, token) {
			return suffix == ".reviewed", nil
		}
	}
	if _, err := c.tree.WriteFile(c.marker+".pending", bytes.NewReader(token), 0600); err != nil {
		return false, ErrLegacy
	}
	return false, nil
}

// Serve runs one inspection or compare-and-install. Errors crossing the wire
// come from a closed vocabulary; no settings or backend output is logged.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	dir, err := os.Getwd()
	if err != nil {
		return ErrPath
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return ErrPath
	}
	if !mountedShare(dir) {
		return json.NewEncoder(out).Encode(Reply{Problem: ErrLegacy.Error()})
	}
	return ServeCheckout(ctx, in, out, dir, LegacyFile)
}

// ServeCheckout processes one request inside the resolved workspace and mount layout.
func ServeCheckout(ctx context.Context, in io.Reader, out io.Writer, dir, legacy string) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	reply, err := process(ctx, in, dir, legacy)
	if err != nil {
		reply = Reply{Problem: err.Error()}
	}
	return json.NewEncoder(out).Encode(reply)
}

func process(ctx context.Context, in io.Reader, dir, legacy string) (Reply, error) {
	var req Request
	b, err := ReadBounded(in, MaxMessage)
	if err != nil || json.Unmarshal(b, &req) != nil || !ValidHash(req.Project) {
		return Reply{}, ErrScope
	}
	c, err := openCheckout(ctx, dir)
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
	if req.Detach {
		if s.Kind != "legacy" || !bytes.Equal(req.Data, s.Data) {
			return Reply{}, ErrChanged
		}
		return Reply{}, install(c, s, s.Data)
	}
	if s.Kind != "regular" || !bytes.Equal(req.Data, s.Data) {
		if err := install(c, s, req.Data); err != nil {
			return Reply{}, err
		}
	}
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

func mountedShare(dir string) bool {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := ReadBounded(f, 4<<20)
	if err != nil {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil || dir == home || dir == filepath.Join(home, ".claude") || strings.HasPrefix(dir, filepath.Join(home, ".claude")+"/") {
		return false
	}
	found := false
	escape := strings.NewReplacer("\\", "\\134", " ", "\\040", "\t", "\\011", "\n", "\\012")
	parent := escape.Replace(filepath.Join(dir, ".claude"))
	for line := range strings.SplitSeq(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) <= 4 {
			continue
		}
		switch fields[4] {
		case filepath.Dir(LegacyFile):
			found = true
		case parent, parent + "/settings.local.json":
			return false
		}
	}
	return found
}
