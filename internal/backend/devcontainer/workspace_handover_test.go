package devcontainer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
)

// setDaemonIsRoot makes up take the root daemon's path, or the ordinary one,
// for the length of the test, whoever runs it.
func setDaemonIsRoot(t *testing.T, root bool) {
	t.Helper()
	old := daemonIsRoot
	daemonIsRoot = func() bool { return root }
	t.Cleanup(func() { daemonIsRoot = old })
}

// handoverFixture is a root daemon with a `devcontainer` and a `docker` on
// PATH, and a chown that only records. Every call of the three lands in one
// file, in order, one line each: calls() reads it.
//
// The fake docker answers `exec` with ids (the output of `id -u && id -g`), or
// fails it when ids is empty. The fake devcontainer logs to stderr like the
// real one and exits lifecycleExit from run-user-commands.
type handoverFixture struct {
	t        *testing.T
	callsLog string
}

// newHandoverFixture builds the fixture and points the package at it.
func newHandoverFixture(t *testing.T, ids string, lifecycleExit int) *handoverFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixtures require Unix")
	}
	dir := t.TempDir()
	fixture := &handoverFixture{t: t, callsLog: filepath.Join(dir, "calls")}
	t.Setenv("HANDOVER_TEST_CALLS", fixture.callsLog)
	t.Setenv("HANDOVER_TEST_IDS", ids)
	t.Setenv(sshAgentSockOverrideEnv, "off")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	cli := `#!/bin/sh
printf 'devcontainer %s\n' "$*" >> "$HANDOVER_TEST_CALLS"
if [ "$1" = run-user-commands ]; then
	echo 'Running the postCreateCommand from devcontainer.json...' >&2
	echo 'npm ci: -e API_KEY=hunter2-secret' >&2
	[ ` + strconv.Itoa(lifecycleExit) + ` -eq 0 ] || exit ` + strconv.Itoa(lifecycleExit) + `
	printf '{"outcome":"success"}\n'
	exit 0
fi
echo 'Container started' >&2
printf '{"outcome":"success","containerId":"cid-123","remoteUser":"node","remoteWorkspaceFolder":"/workspaces/ws"}\n'
`
	docker := `#!/bin/sh
printf 'docker %s\n' "$*" >> "$HANDOVER_TEST_CALLS"
if [ "$1" = exec ]; then
	[ -n "$HANDOVER_TEST_IDS" ] || exit 1
	printf '%s\n' $HANDOVER_TEST_IDS
fi
`
	for name, script := range map[string]string{"devcontainer": cli, "docker": docker} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	setDaemonIsRoot(t, true)
	old := chownWorkspace
	chownWorkspace = func(dir string, uid, gid int) error {
		f, err := os.OpenFile(fixture.callsLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = fmt.Fprintf(f, "chown %s %d:%d\n", dir, uid, gid)
		return err
	}
	t.Cleanup(func() { chownWorkspace = old })
	return fixture
}

// calls returns the recorded calls, one per element, without the `docker ps`
// that up's stale-container sweep makes first.
func (fixture *handoverFixture) calls() []string {
	fixture.t.Helper()
	data, err := os.ReadFile(fixture.callsLog)
	if err != nil {
		fixture.t.Fatal(err)
	}
	var calls []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !strings.HasPrefix(line, "docker ps ") {
			calls = append(calls, line)
		}
	}
	return calls
}

func TestRootDaemonHandsTheWorkspaceOverBeforeTheLifecycleCommands(t *testing.T) {
	fixture := newHandoverFixture(t, "1000 1000", 0)
	ws := t.TempDir()
	var jobLog bytes.Buffer

	res, err := New().UpContext(backend.WithJobLog(context.Background(), &jobLog), backend.UpRequest{WorkspaceDir: ws})
	if err != nil {
		t.Fatalf("UpContext: %v", err)
	}
	if res.ContainerID != "cid-123" || len(res.Warnings) != 0 {
		t.Fatalf("result = %+v, want up's container and no warning", res)
	}

	want := []string{
		"devcontainer up --workspace-folder " + ws + " --skip-post-create",
		"docker exec -u node cid-123 sh -c id -u && id -g",
		"chown " + ws + " 1000:1000",
		"devcontainer run-user-commands --workspace-folder " + ws + " --container-id cid-123",
	}
	got := fixture.calls()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The job's log carries both halves of the up, and who got the workspace.
	for _, line := range []string{"Container started", "handing the workspace to the container's user node (1000:1000)", "Running the postCreateCommand"} {
		if !strings.Contains(jobLog.String(), line) {
			t.Errorf("job log is missing %q:\n%s", line, jobLog.String())
		}
	}
}

func TestRootDaemonRebuildHandsTheWorkspaceOverToo(t *testing.T) {
	fixture := newHandoverFixture(t, "1000 1000", 0)
	ws := t.TempDir()

	if _, err := New().Rebuild("old-cid", ws, nil); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	got := fixture.calls()
	if len(got) != 4 || got[0] != "devcontainer up --workspace-folder "+ws+" --skip-post-create --remove-existing-container" || got[2] != "chown "+ws+" 1000:1000" {
		t.Fatalf("calls:\n%s", strings.Join(got, "\n"))
	}
}

func TestRootDaemonLeavesARootContainersWorkspaceAlone(t *testing.T) {
	fixture := newHandoverFixture(t, "0 0", 0)
	ws := t.TempDir()
	var jobLog bytes.Buffer

	if _, err := New().UpContext(backend.WithJobLog(context.Background(), &jobLog), backend.UpRequest{WorkspaceDir: ws}); err != nil {
		t.Fatalf("UpContext: %v", err)
	}
	got := fixture.calls()
	if len(got) != 3 || !strings.HasPrefix(got[1], "docker exec ") || !strings.HasPrefix(got[2], "devcontainer run-user-commands ") {
		t.Fatalf("calls, want up, the id lookup and the lifecycle commands, no chown:\n%s", strings.Join(got, "\n"))
	}
	if strings.Contains(jobLog.String(), "handing the workspace") {
		t.Errorf("job log reports a handover that did not happen:\n%s", jobLog.String())
	}
}

func TestRootDaemonWarnsWhenTheHandoverFails(t *testing.T) {
	fixture := newHandoverFixture(t, "", 0)
	ws := t.TempDir()
	var jobLog bytes.Buffer

	res, err := New().UpContext(backend.WithJobLog(context.Background(), &jobLog), backend.UpRequest{WorkspaceDir: ws})
	if err != nil {
		t.Fatalf("UpContext: %v", err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "workspace not handed to the container's user") || !strings.Contains(res.Warnings[0], "node") {
		t.Fatalf("warnings = %q, want the failed handover", res.Warnings)
	}
	if !strings.Contains(jobLog.String(), res.Warnings[0]) {
		t.Errorf("the warning is not in the job log:\n%s", jobLog.String())
	}
	// The lifecycle commands still run: they may not need to write at all.
	got := fixture.calls()
	if last := got[len(got)-1]; !strings.HasPrefix(last, "devcontainer run-user-commands ") {
		t.Fatalf("the lifecycle commands did not run after the failed handover:\n%s", strings.Join(got, "\n"))
	}
}

func TestRootDaemonFailsTheUpWhenALifecycleCommandFails(t *testing.T) {
	newHandoverFixture(t, "1000 1000", 1)
	var jobLog bytes.Buffer

	_, err := New().UpContext(backend.WithJobLog(context.Background(), &jobLog), backend.UpRequest{WorkspaceDir: t.TempDir()})
	if err == nil {
		t.Fatal("UpContext succeeded with a failing lifecycle command")
	}
	msg := err.Error()
	if strings.Contains(msg, "hunter2-secret") {
		t.Fatalf("failure detail leaks an -e value:\n%s", msg)
	}
	for _, want := range []string{"devcontainer up failed in the lifecycle commands", "exit status 1", "Running the postCreateCommand", "-e API_KEY=<redacted>"} {
		if !strings.Contains(msg, want) {
			t.Errorf("failure detail is missing %q:\n%s", want, msg)
		}
	}
	if !strings.Contains(jobLog.String(), "Running the postCreateCommand") {
		t.Errorf("the lifecycle log did not reach the job log:\n%s", jobLog.String())
	}
}

func TestOrdinaryDaemonRunsTheLifecycleCommandsInsideUp(t *testing.T) {
	fixture := newHandoverFixture(t, "1000 1000", 0)
	setDaemonIsRoot(t, false)
	ws := t.TempDir()

	if _, err := New().Up(ws, nil); err != nil {
		t.Fatalf("Up: %v", err)
	}
	got := fixture.calls()
	if len(got) != 1 || got[0] != "devcontainer up --workspace-folder "+ws {
		t.Fatalf("calls, want one plain up:\n%s", strings.Join(got, "\n"))
	}
}

func TestLifecycleCommandsGetUpsAgentSocket(t *testing.T) {
	fixture := newHandoverFixture(t, "1000 1000", 0)
	t.Setenv(sshAgentSockOverrideEnv, "/run/user/1000/agent.sock")
	ws := t.TempDir()

	if _, err := New().Up(ws, nil); err != nil {
		t.Fatalf("Up: %v", err)
	}
	got := fixture.calls()
	remoteEnv := " --remote-env SSH_AUTH_SOCK=" + containerSSHSocketPath
	if !strings.Contains(got[0], remoteEnv) {
		t.Fatalf("up did not get the agent socket:\n%s", got[0])
	}
	if last := got[len(got)-1]; !strings.HasSuffix(last, "--container-id cid-123"+remoteEnv) {
		t.Fatalf("the lifecycle commands did not get up's agent socket:\n%s", last)
	}
}

func TestLifecycleOutcomeError(t *testing.T) {
	for _, tc := range []struct {
		name, stdout, want string
	}{
		{"success", `{"outcome":"success"}` + "\n", ""},
		{"no output", "", ""},
		{"not a result", "postCreate said hello\n", ""},
		{"error with detail", `{"outcome":"error","message":"Command failed","description":"postCreateCommand failed."}`, `outcome "error": Command failed postCreateCommand failed.`},
		{"error without detail", `{"outcome":"error"}`, `outcome "error"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := lifecycleOutcomeError([]byte(tc.stdout))
			if got := fmt.Sprint(err); (err == nil) != (tc.want == "") || (err != nil && got != tc.want) {
				t.Fatalf("lifecycleOutcomeError = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestContainerUserIDsRefusesAnAnswerThatIsNotTwoIDs(t *testing.T) {
	for _, ids := range []string{"1000", "node node", "1000 1000 1000", "-1 1000"} {
		newHandoverFixture(t, ids, 0)
		if uid, gid, err := containerUserIDs("cid-123", "node"); err == nil {
			t.Errorf("containerUserIDs(%q) = %d:%d, want an error", ids, uid, gid)
		}
	}
}

func TestContainerUserIDsAsksAsTheImagesUserWhenNoneIsNamed(t *testing.T) {
	fixture := newHandoverFixture(t, "1001 1002", 0)

	uid, gid, err := containerUserIDs("cid-123", "")
	if err != nil || uid != 1001 || gid != 1002 {
		t.Fatalf("containerUserIDs = %d:%d, %v; want 1001:1002", uid, gid, err)
	}
	if got := fixture.calls(); len(got) != 1 || got[0] != "docker exec cid-123 sh -c id -u && id -g" {
		t.Fatalf("calls, want an exec with no -u:\n%s", strings.Join(got, "\n"))
	}
}
