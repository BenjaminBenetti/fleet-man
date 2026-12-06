package server

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/codeserver"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// codeserver.go readies code-server (VS Code for the web) in an instance for
// the GUI's editor panels. The pinned release (internal/codeserver) is copied
// in from the daemon host's cache when the instance does not have it, which
// downloads it once; the server is started unless it runs, and the caller
// learns where it listens. The GUI's bridge reaches it through Forward.
//
// The server listens where Forward dials, which on Docker is every interface
// of the instance, so it takes no request without its password. Its password
// is a secret made in the instance at each start (it never passes through an
// argv, which exec logs record) and handed to the caller as the
// code-server-session cookie the server accepts: with a hashed-password that
// is not argon2, code-server compares that cookie to it.
//
// Everything lives under codeServerDir in the instance's home: a folder per
// release, and the instance's own settings and extensions, which stay when
// the release changes. The server shuts down after codeServerIdle without a
// client.

// codeServerDir is where code-server lives in an instance, under its home.
const codeServerDir = ".fleet/code-server"

// codeServerIdle is how long a server runs on without a client.
const codeServerIdle = 15 * time.Minute

// codeServerStartWait bounds a start, until the server's listening line.
const codeServerStartWait = 30 * time.Second

// codeServerUnpackTimeout bounds unpacking the release in the instance.
const codeServerUnpackTimeout = 5 * time.Minute

// codeServerSettings are the settings a new instance starts with: VS Code
// follows the GUI's light or dark theme and opens straight to the folder.
const codeServerSettings = `{
  "window.autoDetectColorScheme": true,
  "workbench.startupEditor": "none",
  "workbench.secondarySideBar.defaultVisibility": "hidden",
  "telemetry.telemetryLevel": "off"
}`

// codeServerCacheDir is the daemon host's cache of release archives (a var so
// tests keep theirs apart).
var codeServerCacheDir = func() string {
	return filepath.Join(fleetpaths.Dir(), "cache", "code-server")
}

// codeServerFetch returns the release archive for arch from the cache,
// downloading it first when missing (a var so tests serve their own).
var codeServerFetch = codeserver.Ensure

// codeServerCopy writes src into the instance at remotePath (a var so tests
// stand in for the backend's transfer).
var codeServerCopy = func(b backend.Backend, workspaceDir string, src io.Reader, remotePath string) error {
	return b.CopyFile(workspaceDir, src, remotePath, 0o600)
}

// codeServerBackend is the backend handle a prepare uses (a var so tests can
// stand one in).
var codeServerBackend = editorBackend

// codeServerStarts serializes the prepares of one instance: two panels opened
// at once would otherwise both copy the release in, or both start a server.
var codeServerStarts keyedLocks

// PrepareCodeServer readies code-server in the instance and says where it
// listens; the steps under way come first.
func (s *service) PrepareCodeServer(req *fleetgrpc.PrepareCodeServerRequest, stream grpc.ServerStreamingServer[fleetgrpc.PrepareCodeServerEvent]) error {
	inst, err := resolveServerInstance(req.GetFleet(), req.GetInstance())
	if err != nil {
		return err
	}
	if inst.Status != fleet.StatusRunning {
		return status.Errorf(codes.FailedPrecondition, "%s/%s is %s: start it first", req.GetFleet(), inst.Name, inst.Status)
	}
	step := throttledSteps(func(st *fleetgrpc.CodeServerStep) {
		_ = stream.Send(&fleetgrpc.PrepareCodeServerEvent{Kind: &fleetgrpc.PrepareCodeServerEvent_Step{Step: st}})
	})
	ready, err := prepareCodeServer(stream.Context(), req.GetFleet()+"/"+inst.Name, inst, codeServerBackend(inst), step)
	if err != nil {
		flog.Warn("code-server prepare failed", "fleet", req.GetFleet(), "instance", inst.Name, "err", err)
		return err
	}
	flog.Info("code-server ready", "fleet", req.GetFleet(), "instance", inst.Name, "port", ready.GetPort())
	return stream.Send(&fleetgrpc.PrepareCodeServerEvent{Kind: &fleetgrpc.PrepareCodeServerEvent_Ready{Ready: ready}})
}

// stepFunc reports a step: text, and the bytes it moved of total.
type stepFunc func(text string, done, total int64)

// throttledSteps reports steps through send, a byte count no more than a few
// times a second: a download reports every read.
func throttledSteps(send func(*fleetgrpc.CodeServerStep)) stepFunc {
	var mu sync.Mutex
	var last time.Time
	var lastText string
	return func(text string, done, total int64) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if text == lastText && done != total && now.Sub(last) < 200*time.Millisecond {
			return
		}
		last, lastText = now, text
		send(&fleetgrpc.CodeServerStep{Text: text, Done: done, Total: total})
	}
}

// prepareCodeServer readies code-server in inst, of key, through b.
func prepareCodeServer(ctx context.Context, key string, inst *fleet.Instance, b backend.Backend, step stepFunc) (*fleetgrpc.CodeServerReady, error) {
	unlock := codeServerStarts.lock(key)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	host := browserBindAddr(b)
	if host == "" {
		host = "0.0.0.0"
	}
	step("Starting VS Code", 0, 0)
	st, err := runCodeServerScript(b, inst.WorkspaceDir, host, "")
	if err != nil {
		return nil, err
	}
	if st.missing {
		archive, err := installCodeServer(ctx, inst, b, st, step)
		if err != nil {
			return nil, err
		}
		step("Starting VS Code", 0, 0)
		if st, err = runCodeServerScript(b, inst.WorkspaceDir, host, archive); err != nil {
			return nil, err
		}
		if st.missing {
			return nil, status.Error(codes.Internal, "VS Code is still missing from the instance after it was copied in")
		}
	}
	return &fleetgrpc.CodeServerReady{
		Port:    int32(st.port),
		Session: st.session,
		Folder:  codeServerFolder(ctx, inst, b, st),
		Version: codeserver.Version,
	}, nil
}

// installCodeServer copies the release archive into the instance, which st
// describes, and returns where it put it: the start script unpacks it.
func installCodeServer(ctx context.Context, inst *fleet.Instance, b backend.Backend, st codeServerState, step stepFunc) (string, error) {
	arch := unameArch(st.machine)
	if !strings.EqualFold(st.os, "linux") || !codeserver.Supported(arch) {
		return "", status.Errorf(codes.FailedPrecondition, "VS Code runs in Linux instances on amd64 or arm64, not on %s %s", st.os, st.machine)
	}
	if st.home == "" {
		return "", status.Error(codes.FailedPrecondition, "the instance's user has no home folder for VS Code")
	}
	dir := codeServerCacheDir()
	archive, ok := codeserver.Cached(dir, arch)
	if !ok {
		text := "Downloading VS Code " + codeserver.Version
		step(text, 0, 0)
		var err error
		archive, err = codeServerFetch(ctx, dir, arch, func(done, total int64) { step(text, done, total) })
		if err != nil {
			if ctx.Err() != nil {
				return "", status.FromContextError(ctx.Err()).Err()
			}
			return "", status.Errorf(codes.Unavailable, "%v", err)
		}
	}
	f, err := os.Open(archive)
	if err != nil {
		return "", status.Errorf(codes.Internal, "open the cached VS Code: %v", err)
	}
	defer f.Close()
	size := int64(0)
	if info, err := f.Stat(); err == nil {
		size = info.Size()
	}
	text := "Copying VS Code into the instance"
	step(text, 0, size)
	remote := path.Join(st.home, codeServerDir, ".incoming-"+codeserver.Version+".tar.gz")
	src := &stepReader{r: f, total: size, report: func(done, total int64) { step(text, done, total) }}
	if err := codeServerCopy(b, inst.WorkspaceDir, src, remote); err != nil {
		return "", status.Errorf(codes.Unavailable, "copy VS Code into the instance: %v", err)
	}
	return remote, nil
}

// stepReader reports what is read through it.
type stepReader struct {
	r           io.Reader
	done, total int64
	report      func(done, total int64)
}

func (s *stepReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.done += int64(n)
	s.report(s.done, s.total)
	return n, err
}

// codeServerFolder is the folder VS Code opens: the workspace folder where the
// backend knows it, else where its commands run.
func codeServerFolder(ctx context.Context, inst *fleet.Instance, b backend.Backend, st codeServerState) string {
	if target, ok := b.(backend.EditorTarget); ok {
		if info, err := target.EditorInfo(ctx, inst.ContainerID); err == nil && info.WorkspaceFolder != "" {
			return info.WorkspaceFolder
		}
	}
	if st.pwd != "" {
		return st.pwd
	}
	return st.home
}

// codeServerState is what the start script found and did in an instance.
type codeServerState struct {
	home, pwd   string
	os, machine string
	// missing: the release is not in the instance, so nothing runs.
	missing bool
	// port and session are those of the running server.
	port    int
	session string
}

// runCodeServerScript starts code-server in the instance unless it runs,
// after unpacking archive (a path in the instance) when one is given; a
// state with missing set says the release has to be copied in first.
func runCodeServerScript(b backend.Backend, workspaceDir, host, archive string) (codeServerState, error) {
	argv := []string{"sh", "-c", codeServerScript, "fleet-code-server", codeserver.Version, host,
		strconv.Itoa(int(codeServerIdle / time.Second)), strconv.Itoa(int(codeServerStartWait / (100 * time.Millisecond))), codeServerSettings}
	if archive != "" {
		argv = append(argv, archive)
	}
	timeout := codeServerStartWait + 30*time.Second
	if archive != "" {
		timeout += codeServerUnpackTimeout
	}
	// Quiet: the script would fill the log at every open; the RPC logs the outcome.
	out, err := b.ExecCommandQuiet(workspaceDir, argv).CombinedOutputWithTimeout(timeout)
	st := parseCodeServerState(string(out))
	if err == nil && (st.missing || (st.port > 0 && st.session != "")) {
		return st, nil
	}
	return st, codeServerScriptError(string(out), err)
}

// parseCodeServerState reads the start script's report.
func parseCodeServerState(out string) codeServerState {
	var st codeServerState
	for _, line := range strings.Split(out, "\n") {
		word, rest, _ := strings.Cut(strings.TrimRight(line, "\r"), " ")
		switch word {
		case "HOME":
			st.home = rest
		case "PWD":
			st.pwd = rest
		case "PLATFORM":
			if f := strings.Fields(rest); len(f) == 2 {
				st.os, st.machine = f[0], f[1]
			}
		case "MISSING":
			st.missing = true
		case "RUNNING", "STARTED":
			st.port, _ = strconv.Atoi(strings.TrimSpace(rest))
		case "SESSION":
			st.session = strings.TrimSpace(rest)
		}
	}
	return st
}

// codeServerScriptError says why the start script failed, from its output
// (the session never in it).
func codeServerScriptError(out string, err error) error {
	var lines []string
	reason := ""
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		word, rest, _ := strings.Cut(line, " ")
		switch word {
		case "HOME", "PWD", "PLATFORM", "SESSION", "RUNNING", "STARTED":
		case "UNPACK_FAILED":
			reason = "could not unpack VS Code in the instance"
		case "RUN_FAILED":
			reason = "VS Code does not run in this instance (it needs glibc, which Alpine images lack)"
			if rest != "" {
				lines = append(lines, rest)
			}
		case "START_FAILED":
			reason = "VS Code did not start"
			if rest != "" {
				lines = append(lines, rest)
			}
		default:
			if line != "" {
				lines = append(lines, line)
			}
		}
	}
	if reason == "" {
		reason = "could not start VS Code"
		if err != nil {
			reason = fmt.Sprintf("%s: %v", reason, err)
		}
	}
	if len(lines) > 0 {
		reason += ": " + strings.Join(lines, "\n")
	}
	return status.Error(codes.Unavailable, reason)
}

// codeServerScript is the start script, run as
// `sh -c <script> fleet-code-server <version> <host> <idle seconds>
// <start wait, in tenths of a second> <settings> [<archive>]`. It reports HOME, PWD and PLATFORM, unpacks the
// archive when given, then answers MISSING when the release is not there, or
// RUNNING/STARTED <port> and SESSION <secret> for the server that runs.
//
// A server counts as running when its pid file names a live process of this
// release with a port and a password: a restarted container gives its pid to
// others, and one of an earlier release is replaced. Its password is the
// hashed-password of its config, made at its start.
const codeServerScript = `
set -u
ver="$1"; host="$2"; idle="$3"; ticks="$4"; settings="$5"; archive="${6:-}"
echo "HOME ${HOME:-}"
echo "PWD $(pwd)"
echo "PLATFORM $(uname -s 2>/dev/null) $(uname -m 2>/dev/null)"
if [ -z "${HOME:-}" ]; then
  echo "START_FAILED its user has no HOME"
  exit 1
fi
base="$HOME/.fleet/code-server"
bin="$base/$ver/bin/code-server"
mkdir -p "$base" || exit 1
chmod 700 "$base" 2>/dev/null || true
if [ -n "$archive" ]; then
  tmp="$base/.unpack.$$"
  rm -rf "$tmp"
  mkdir -p "$tmp" || exit 1
  if ! out="$(tar -xzf "$archive" -C "$tmp" --strip-components=1 2>&1)"; then
    rm -rf "$tmp" "$archive"
    echo UNPACK_FAILED
    printf '%s\n' "$out" | tail -n 5
    exit 1
  fi
  rm -f "$archive"
  if ! out="$("$tmp/bin/code-server" --config "$tmp/.check.yaml" --version 2>&1)"; then
    rm -rf "$tmp"
    echo "RUN_FAILED $(printf '%s' "$out" | tail -n 3 | tr '\n' ' ')"
    exit 1
  fi
  rm -f "$tmp/.check.yaml"
  rm -rf "$base/$ver"
  mv "$tmp" "$base/$ver" || exit 1
  for old in "$base"/[0-9]*; do
    [ "$old" = "$base/$ver" ] || rm -rf "$old"
  done
fi
if [ ! -x "$bin" ]; then
  echo MISSING
  exit 0
fi
pid="$(cat "$base/server.pid" 2>/dev/null)"
if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
  port="$(cat "$base/server.port" 2>/dev/null)"
  secret="$(sed -n 's/^hashed-password: //p' "$base/config.yaml" 2>/dev/null)"
  if grep -qF "/.fleet/code-server/$ver" "/proc/$pid/cmdline" 2>/dev/null && [ -n "$port" ] && [ -n "$secret" ]; then
    echo "RUNNING $port"
    echo "SESSION $secret"
    exit 0
  fi
  if grep -qF "/.fleet/code-server/" "/proc/$pid/cmdline" 2>/dev/null; then
    kill "$pid" 2>/dev/null || true
    i=0
    while [ "$i" -lt 50 ] && kill -0 "$pid" 2>/dev/null; do sleep 0.1; i=$((i+1)); done
    kill -9 "$pid" 2>/dev/null || true
  fi
fi
secret="$(od -An -tx1 -N32 /dev/urandom 2>/dev/null | tr -d ' \n')"
if [ "${#secret}" -ne 64 ]; then
  echo "START_FAILED no random bytes for its password"
  exit 1
fi
(umask 077 && printf 'hashed-password: %s\n' "$secret" > "$base/config.yaml") || exit 1
mkdir -p "$base/data/User" "$base/extensions" || exit 1
[ -e "$base/data/User/settings.json" ] || printf '%s\n' "$settings" > "$base/data/User/settings.json"
rm -f "$base/server.pid" "$base/server.port"
: > "$base/server.log"
unset PASSWORD HASHED_PASSWORD
nohup "$bin" --config "$base/config.yaml" --auth password --bind-addr "$host:0" \
  --user-data-dir "$base/data" --extensions-dir "$base/extensions" \
  --disable-telemetry --disable-update-check --disable-workspace-trust \
  --disable-getting-started-override --idle-timeout-seconds "$idle" \
  >>"$base/server.log" 2>&1 </dev/null &
pid=$!
i=0
while [ "$i" -lt "$ticks" ]; do
  port="$(sed -n 's|.*HTTP server listening on http://.*:\([0-9][0-9]*\)/.*|\1|p' "$base/server.log" 2>/dev/null | head -n 1)"
  if [ -n "$port" ]; then
    echo "$pid" > "$base/server.pid"
    echo "$port" > "$base/server.port"
    echo "STARTED $port"
    echo "SESSION $secret"
    exit 0
  fi
  if ! kill -0 "$pid" 2>/dev/null; then
    echo START_FAILED
    tail -n 20 "$base/server.log"
    exit 1
  fi
  sleep 0.1
  i=$((i+1))
done
kill "$pid" 2>/dev/null || true
echo START_FAILED
tail -n 20 "$base/server.log"
exit 1
`
