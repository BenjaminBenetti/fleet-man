package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend/backendtest"
	"github.com/BenjaminBenetti/fleet-man/internal/codeserver"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeCodeServer is a code-server that prints the listening line of a real
// one, records its arguments, and runs until it is told to stop.
const fakeCodeServer = `#!/bin/sh
for a in "$@"; do [ "$a" = --version ] && { echo "4.149.0 fake"; exit 0; }; done
printf '%s\n' "$@" > "$HOME/.fake-args"
echo "[2026-12-06T00:00:00.000Z] info  HTTP server listening on http://0.0.0.0:43117/"
trap 'exit 0' TERM INT
while :; do sleep 0.1; done
`

// fakeRelease is a release archive whose code-server is script.
func fakeRelease(t *testing.T, script string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	top := "code-server-" + codeserver.Version + "-linux-amd64/"
	for _, h := range []*tar.Header{
		{Name: top, Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: top + "bin/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: top + "bin/code-server", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(script))},
	} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte(script))
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

// codeServerRig is an instance of a stub backend, the daemon's cache and a
// release to download into it.
type codeServerRig struct {
	stub    *backendtest.Stub
	inst    *fleet.Instance
	home    string
	cache   string
	release []byte

	mu      sync.Mutex
	fetches int
	steps   []string
}

func newCodeServerRig(t *testing.T, release []byte) *codeServerRig {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the start script reads /proc, as in an instance")
	}
	stub := backendtest.NewStub(t)
	ws := t.TempDir()
	up, err := stub.Up(ws, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := stub.Container(up.ContainerID)
	rig := &codeServerRig{
		stub:    stub,
		inst:    &fleet.Instance{Name: "one", ContainerID: up.ContainerID, WorkspaceDir: ws, Status: fleet.StatusRunning},
		home:    c.Home,
		cache:   t.TempDir(),
		release: release,
	}
	rig.setPlatform(t, "Linux", "x86_64")
	oldDir, oldFetch := codeServerCacheDir, codeServerFetch
	codeServerCacheDir = func() string { return rig.cache }
	codeServerFetch = func(_ context.Context, dir, arch string, progress codeserver.Progress) (string, error) {
		rig.mu.Lock()
		rig.fetches++
		rig.mu.Unlock()
		p := filepath.Join(dir, codeserver.ArchiveName(arch))
		progress(int64(len(rig.release)), int64(len(rig.release)))
		return p, os.WriteFile(p, rig.release, 0o644)
	}
	t.Cleanup(func() {
		codeServerCacheDir, codeServerFetch = oldDir, oldFetch
		rig.stop()
	})
	return rig
}

// setPlatform makes the container's uname answer osName and machine.
func (r *codeServerRig) setPlatform(t *testing.T, osName, machine string) {
	t.Helper()
	bin := filepath.Join(filepath.Dir(r.home), "bin")
	script := "#!/bin/sh\ncase \"$1\" in -s) echo " + osName + ";; -m) echo " + machine + ";; *) echo " + osName + ";; esac\n"
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "uname"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (r *codeServerRig) base() string { return filepath.Join(r.home, codeServerDir) }

func (r *codeServerRig) prepare() (*fleetgrpc.CodeServerReady, error) {
	return prepareCodeServer(context.Background(), "fleet/one", r.inst, r.stub, func(text string, _, _ int64) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if len(r.steps) == 0 || r.steps[len(r.steps)-1] != text {
			r.steps = append(r.steps, text)
		}
	})
}

// pid is the running server's, from its pid file.
func (r *codeServerRig) pid() int {
	b, _ := os.ReadFile(filepath.Join(r.base(), "server.pid"))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

// stop ends the server, as its idle timeout would.
func (r *codeServerRig) stop() {
	if pid := r.pid(); pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		for i := 0; i < 50 && syscall.Kill(pid, 0) == nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	}
}

func (r *codeServerRig) takeSteps() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.steps
	r.steps = nil
	return s
}

func TestPrepareCodeServerInstallsThenReusesTheServer(t *testing.T) {
	rig := newCodeServerRig(t, fakeRelease(t, fakeCodeServer))
	ready, err := rig.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if ready.GetPort() != 43117 || ready.GetVersion() != codeserver.Version || ready.GetFolder() != rig.inst.WorkspaceDir {
		t.Fatalf("ready = %+v", ready)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(ready.GetSession()) {
		t.Fatalf("session %q is not 32 random bytes in hex", ready.GetSession())
	}
	want := []string{"Starting VS Code", "Downloading VS Code " + codeserver.Version, "Copying VS Code into the instance", "Starting VS Code"}
	if got := rig.takeSteps(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("steps = %q, want %q", got, want)
	}

	cfg := filepath.Join(rig.base(), "config.yaml")
	info, err := os.Stat(cfg)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config.yaml: %v, mode %v", err, info.Mode())
	}
	if b, _ := os.ReadFile(cfg); string(b) != "hashed-password: "+ready.GetSession()+"\n" {
		t.Errorf("config.yaml = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(rig.base(), "data", "User", "settings.json")); string(b) != codeServerSettings+"\n" {
		t.Errorf("settings.json = %q", b)
	}
	args, _ := os.ReadFile(filepath.Join(rig.home, ".fake-args"))
	for _, want := range []string{"--auth\npassword\n", "--bind-addr\n0.0.0.0:0\n", "--idle-timeout-seconds\n900\n", "--user-data-dir\n" + rig.base() + "/data\n", "--extensions-dir\n" + rig.base() + "/extensions\n", "--disable-telemetry\n"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("server args lack %q:\n%s", want, args)
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(rig.base(), ".incoming-*")); len(matches) != 0 {
		t.Errorf("the copied archive is still there: %v", matches)
	}

	again, err := rig.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if again.GetSession() != ready.GetSession() || again.GetPort() != ready.GetPort() {
		t.Errorf("a second prepare started another server: %+v then %+v", ready, again)
	}
	if got := rig.takeSteps(); strings.Join(got, "|") != "Starting VS Code" {
		t.Errorf("second prepare's steps = %q", got)
	}
	if rig.fetches != 1 {
		t.Errorf("fetched %d times, want once", rig.fetches)
	}
}

func TestPrepareCodeServerRestartsAServerThatStopped(t *testing.T) {
	rig := newCodeServerRig(t, fakeRelease(t, fakeCodeServer))
	first, err := rig.prepare()
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(rig.base(), "data", "User", "settings.json")
	if err := os.WriteFile(settings, []byte(`{"editor.fontSize": 20}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rig.stop()
	second, err := rig.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if second.GetSession() == first.GetSession() {
		t.Error("a new server kept the old one's password")
	}
	if b, _ := os.ReadFile(settings); string(b) != `{"editor.fontSize": 20}` {
		t.Errorf("the user's settings were replaced: %q", b)
	}
	if rig.fetches != 1 {
		t.Errorf("fetched %d times, want once", rig.fetches)
	}
}

func TestPrepareCodeServerUsesTheCachedRelease(t *testing.T) {
	rig := newCodeServerRig(t, fakeRelease(t, fakeCodeServer))
	if err := os.WriteFile(filepath.Join(rig.cache, codeserver.ArchiveName("amd64")), rig.release, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.prepare(); err != nil {
		t.Fatal(err)
	}
	if rig.fetches != 0 {
		t.Errorf("downloaded a release the cache holds")
	}
	for _, s := range rig.takeSteps() {
		if strings.HasPrefix(s, "Downloading") {
			t.Errorf("reported %q", s)
		}
	}
}

func TestPrepareCodeServerReplacesAnEarlierRelease(t *testing.T) {
	rig := newCodeServerRig(t, fakeRelease(t, fakeCodeServer))
	// An earlier release, running: what an instance has after fleet updates.
	oldBin := filepath.Join(rig.base(), "1.0.0", "bin", "code-server")
	if err := os.MkdirAll(filepath.Dir(oldBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldBin, []byte(fakeCodeServer), 0o755); err != nil {
		t.Fatal(err)
	}
	old, err := os.StartProcess(oldBin, []string{oldBin, "--port"}, &os.ProcAttr{Env: []string{"HOME=" + rig.home, "PATH=/usr/bin:/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _, _ = old.Wait(); close(exited) }()
	t.Cleanup(func() { _ = old.Kill() })
	for name, body := range map[string]string{"server.pid": strconv.Itoa(old.Pid), "server.port": "40000", "config.yaml": "hashed-password: old\n"} {
		if err := os.WriteFile(filepath.Join(rig.base(), name), []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ready, err := rig.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if ready.GetSession() == "old" || ready.GetPort() != 43117 {
		t.Errorf("ready = %+v, want the new release's server", ready)
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Error("the earlier release's server still runs")
	}
	if _, err := os.Stat(filepath.Join(rig.base(), "1.0.0")); !os.IsNotExist(err) {
		t.Errorf("the earlier release is still there: %v", err)
	}
}

func TestPrepareCodeServerSaysWhenItCannotRun(t *testing.T) {
	rig := newCodeServerRig(t, fakeRelease(t, "#!/bin/sh\necho 'node: not found' >&2\nexit 127\n"))
	_, err := rig.prepare()
	if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "glibc") || !strings.Contains(err.Error(), "node: not found") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.base(), codeserver.Version)); !os.IsNotExist(err) {
		t.Error("a release that does not run was kept")
	}
}

func TestPrepareCodeServerRefusesAnotherPlatform(t *testing.T) {
	rig := newCodeServerRig(t, fakeRelease(t, fakeCodeServer))
	rig.setPlatform(t, "Linux", "riscv64")
	_, err := rig.prepare()
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "riscv64") {
		t.Fatalf("err = %v", err)
	}
	if rig.fetches != 0 {
		t.Error("downloaded a release for a platform it does not run on")
	}
}

func TestPrepareCodeServerSharesOneInstall(t *testing.T) {
	rig := newCodeServerRig(t, fakeRelease(t, fakeCodeServer))
	var wg sync.WaitGroup
	sessions := make([]string, 3)
	for i := range sessions {
		wg.Go(func() {
			ready, err := rig.prepare()
			if err != nil {
				t.Error(err)
				return
			}
			sessions[i] = ready.GetSession()
		})
	}
	wg.Wait()
	if sessions[0] == "" || sessions[0] != sessions[1] || sessions[1] != sessions[2] {
		t.Errorf("three opens at once got %q", sessions)
	}
	if rig.fetches != 1 {
		t.Errorf("fetched %d times, want once", rig.fetches)
	}
}

func TestCodeServerScriptErrorKeepsTheSessionOut(t *testing.T) {
	err := codeServerScriptError("HOME /h\nSESSION abc123\nSTART_FAILED\nboom: port in use\n", io.EOF)
	if strings.Contains(err.Error(), "abc123") || !strings.Contains(err.Error(), "port in use") || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("err = %v", err)
	}
}

func TestThrottledStepsKeepsTheLastAndEveryChange(t *testing.T) {
	var got []string
	step := throttledSteps(func(s *fleetgrpc.CodeServerStep) {
		got = append(got, s.GetText()+":"+strconv.FormatInt(s.GetDone(), 10))
	})
	step("a", 0, 10)
	for i := int64(1); i < 10; i++ {
		step("a", i, 10)
	}
	step("a", 10, 10)
	step("b", 0, 0)
	if strings.Join(got, ",") != "a:0,a:10,b:0" {
		t.Errorf("sent %v", got)
	}
}
