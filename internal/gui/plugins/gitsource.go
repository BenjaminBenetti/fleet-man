package plugins

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A registry is fetched by the git of this machine into a bare repository of
// fleet's own, and read from there by object: nothing is checked out, so no
// filter, hook, attribute or submodule of the registry's runs or is followed.

const (
	// fetchTimeout bounds talking to a registry's host.
	gitFetchTimeout = 2 * time.Minute
	// gitReadTimeout bounds reading what was fetched.
	gitReadTimeout = 30 * time.Second
	// maxGitOutput bounds what one git command may print.
	maxGitOutput = 32 << 20
)

// ---- addresses -----------------------------------------------------------------------

var (
	scpLike    = regexp.MustCompile(`^(?:([A-Za-z0-9._-]+)@)?([A-Za-z0-9.-]+):([^:].*)$`)
	hostName   = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	branchName = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)
	objectID   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// gitSource is a registry's address, checked: HTTPS, SSH, or file:// for a
// repository on this machine.
type gitSource struct {
	URL string
	// Protocol is git's name of its transport: https, ssh or file.
	Protocol string
}

// parseSource checks a registry's address. One that carries a password or
// token is refused, so that none is written to settings, logs or errors; git
// asks the user's credential helper or SSH agent instead.
func parseSource(raw string) (gitSource, error) {
	s := strings.TrimSpace(raw)
	bad := func(why string) (gitSource, error) {
		return gitSource{}, fmt.Errorf("not a registry address fleet takes: %s", why)
	}
	switch {
	case s == "":
		return bad("it is empty")
	case len(s) > 2048:
		return bad("it is too long")
	case strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f }):
		return bad("it has spaces or control characters")
	case strings.HasPrefix(s, "-"):
		return bad("it starts with a dash")
	}
	if !strings.Contains(s, "://") {
		m := scpLike.FindStringSubmatch(s)
		if m == nil || strings.Contains(s, "::") {
			return bad("use https://, ssh://, user@host:path or file:///path")
		}
		if !hostName.MatchString(m[2]) || strings.HasPrefix(m[3], "-") {
			return bad("its host or path is not one")
		}
		return gitSource{URL: s, Protocol: "ssh"}, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return bad("it does not parse")
	}
	if u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return bad("it has a query or fragment")
	}
	switch u.Scheme {
	case "https":
		if u.User != nil {
			return bad("it has a user name or token in it; let git's credential helper sign in instead")
		}
	case "ssh":
		if _, has := u.User.Password(); has {
			return bad("it has a password in it; use an SSH key")
		}
		if strings.HasPrefix(u.User.Username(), "-") {
			return bad("its user name starts with a dash")
		}
	case "file":
		if u.Host != "" || u.User != nil || !filepath.IsAbs(filepath.FromSlash(u.Path)) {
			return bad("a file:// address is of a folder on this machine: file:///path/to/repo")
		}
		return gitSource{URL: s, Protocol: "file"}, nil
	default:
		return bad("use https://, ssh://, user@host:path or file:///path")
	}
	host := u.Hostname()
	if host == "" || !hostName.MatchString(host) {
		return bad("its host is not one")
	}
	if u.Path == "" || u.Path == "/" || strings.HasPrefix(strings.TrimPrefix(u.Path, "/"), "-") {
		return bad("it names no repository")
	}
	return gitSource{URL: s, Protocol: u.Scheme}, nil
}

// validBranch says why name cannot be a branch to follow.
func validBranch(name string) error {
	if len(name) > 200 || !branchName.MatchString(name) || strings.Contains(name, "..") || strings.Contains(name, "//") ||
		strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") || strings.Contains(name, "/.") {
		return fmt.Errorf("%q is not a branch name", name)
	}
	return nil
}

// ---- running git ----------------------------------------------------------------------

// gitRepo is a bare repository of fleet's that fetches from one source.
type gitRepo struct {
	dir string
	src gitSource
}

// gitEnv is this process's environment without what would point git elsewhere,
// and with only the source's transport allowed.
func gitEnv(protocol string) []string {
	keep := map[string]bool{"GIT_SSH": true, "GIT_SSH_COMMAND": true, "GIT_SSH_VARIANT": true}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "GIT_") && !keep[name] {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"GIT_ALLOW_PROTOCOL="+protocol,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_NO_LAZY_FETCH=1",
		"LC_ALL=C",
	)
}

// gitConfig is what every command runs with, whatever the user's or the
// repository's own configuration says.
var gitConfig = []string{
	"-c", "core.hooksPath=" + os.DevNull,
	"-c", "core.fsmonitor=false",
	"-c", "gc.auto=0",
	"-c", "maintenance.auto=false",
	"-c", "transfer.fsckObjects=true",
	"-c", "fetch.recurseSubmodules=false",
	"-c", "submodule.recurse=false",
	"-c", "protocol.version=2",
}

func (g gitRepo) command(ctx context.Context, args ...string) *exec.Cmd {
	full := append([]string{"--git-dir=" + g.dir}, gitConfig...)
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Dir = g.dir
	cmd.Env = gitEnv(g.src.Protocol)
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// run runs git, and answers with what it printed, which is at most limit.
func (g gitRepo) run(ctx context.Context, timeout time.Duration, stdin io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := g.command(ctx, args...)
	var out, errOut limitedBuffer
	out.limit, errOut.limit = maxGitOutput, 64<<10
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &out, &errOut
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], ctx.Err())
	}
	if err != nil {
		return nil, gitError(args[0], errOut.String(), err)
	}
	if out.over {
		return nil, fmt.Errorf("git %s printed more than %d MB", args[0], maxGitOutput>>20)
	}
	return out.Bytes(), nil
}

type limitedBuffer struct {
	bytes.Buffer
	limit int
	over  bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); len(p) > room {
		b.over = true
		b.Buffer.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

var credentials = regexp.MustCompile(`://[^/@\s]*@`)

// gitError is what git said went wrong, short, and without what may be a
// secret in an address.
func gitError(what, stderr string, err error) error {
	var lines []string
	for _, l := range strings.Split(stderr, "\n") {
		l = strings.TrimSpace(strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f {
				return -1
			}
			return r
		}, l))
		if l != "" && !strings.HasPrefix(l, "hint:") {
			lines = append(lines, l)
		}
	}
	msg := err.Error()
	if len(lines) > 0 {
		msg = strings.Join(lines[max(0, len(lines)-2):], " ")
	}
	msg = credentials.ReplaceAllString(msg, "://***@")
	if len(msg) > 400 {
		msg = msg[:400] + "…"
	}
	return fmt.Errorf("git %s: %s", what, msg)
}

// ---- the repository ------------------------------------------------------------------

// init makes the repository if it is not there: bare, with no hooks.
func (g gitRepo) init(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(g.dir, "HEAD")); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(g.dir), 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "init", "--bare", "--quiet", "--template=", "--", g.dir)
	cmd.Env = gitEnv(g.src.Protocol)
	var errOut limitedBuffer
	errOut.limit = 64 << 10
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("plugin registries need git, which is not installed")
		}
		return gitError("init", errOut.String(), err)
	}
	return nil
}

// defaultBranch asks the source which branch its HEAD is.
func (g gitRepo) defaultBranch(ctx context.Context) (string, error) {
	out, err := g.run(ctx, gitFetchTimeout, nil, "ls-remote", "--symref", "--", g.src.URL, "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			name, _, _ := strings.Cut(ref, "\t")
			if validBranch(name) == nil {
				return name, nil
			}
		}
	}
	return "", errors.New("the repository does not say which its default branch is: add it again with a branch")
}

// fetch fetches a branch's last commit, and answers with its id.
func (g gitRepo) fetch(ctx context.Context, branch string) (string, error) {
	if err := validBranch(branch); err != nil {
		return "", err
	}
	const ref = "refs/fleet/fetched"
	if _, err := g.run(ctx, gitFetchTimeout, nil, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules",
		"--depth=1", "--", g.src.URL, "+refs/heads/"+branch+":"+ref); err != nil {
		return "", err
	}
	return g.commit(ctx, ref)
}

// commit is the id of the commit that rev names, if it is here.
func (g gitRepo) commit(ctx context.Context, rev string) (string, error) {
	out, err := g.run(ctx, gitReadTimeout, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%s is not here", rev)
	}
	id := strings.TrimSpace(string(out))
	if !objectID.MatchString(id) {
		return "", fmt.Errorf("%s is not a commit", rev)
	}
	return id, nil
}

// pin keeps a commit referenced.
func (g gitRepo) pin(ctx context.Context, ref, commit string) error {
	_, err := g.run(ctx, gitReadTimeout, nil, "update-ref", "--no-deref", ref, commit)
	return err
}

// treeEntry is a line of ls-tree.
type treeEntry struct {
	Mode string
	Type string
	OID  string
	Size int64
	// Path is from the top of the repository.
	Path string
}

// listTree lists everything under prefix of a commit, folders too.
func (g gitRepo) listTree(ctx context.Context, commit, prefix string) ([]treeEntry, error) {
	if !objectID.MatchString(commit) {
		return nil, fmt.Errorf("%q is not a commit id", commit)
	}
	out, err := g.run(ctx, gitReadTimeout, nil, "ls-tree", "-r", "-t", "-l", "-z", "--full-tree", commit, "--", prefix)
	if err != nil {
		return nil, err
	}
	var list []treeEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, path, ok := bytes.Cut(rec, []byte{'\t'})
		f := strings.Fields(string(meta))
		if !ok || len(f) != 4 || !objectID.MatchString(f[2]) {
			return nil, fmt.Errorf("git ls-tree: cannot read %q", rec)
		}
		e := treeEntry{Mode: f[0], Type: f[1], OID: f[2], Path: string(path), Size: -1}
		if f[3] != "-" {
			if e.Size, err = strconv.ParseInt(f[3], 10, 64); err != nil {
				return nil, fmt.Errorf("git ls-tree: %w", err)
			}
		}
		list = append(list, e)
	}
	return list, nil
}

// readBlobs reads blobs whose sizes are known, and hands each to fn in order.
// fn must read all of r.
func (g gitRepo) readBlobs(ctx context.Context, list []treeEntry, fn func(e treeEntry, r io.Reader) error) error {
	if len(list) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	cmd := g.command(ctx, "cat-file", "--batch")
	var in bytes.Buffer
	for _, e := range list {
		if !objectID.MatchString(e.OID) {
			return fmt.Errorf("%q is not an object id", e.OID)
		}
		in.WriteString(e.OID + "\n")
	}
	cmd.Stdin = &in
	var errOut limitedBuffer
	errOut.limit = 64 << 10
	cmd.Stderr = &errOut
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	r := bufio.NewReader(stdout)
	readErr := func() error {
		for _, e := range list {
			head, err := r.ReadString('\n')
			if err != nil {
				return fmt.Errorf("git cat-file: %w", err)
			}
			f := strings.Fields(head)
			if len(f) != 3 || f[0] != e.OID || f[1] != "blob" {
				return fmt.Errorf("%s is missing or not a file", e.Path)
			}
			size, err := strconv.ParseInt(f[2], 10, 64)
			if err != nil || size != e.Size {
				return fmt.Errorf("%s is not the size it was listed as", e.Path)
			}
			body := io.LimitReader(r, size)
			if err := fn(e, body); err != nil {
				return err
			}
			if _, err := io.Copy(io.Discard, body); err != nil {
				return err
			}
			if b, err := r.ReadByte(); err != nil || b != '\n' {
				return errors.New("git cat-file: its output is not as expected")
			}
		}
		return nil
	}()
	if readErr != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return readErr
	}
	if waitErr != nil {
		return gitError("cat-file", errOut.String(), waitErr)
	}
	return nil
}
