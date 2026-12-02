package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
)

func TestRunProbeWithTimeout_CapturesOutput(t *testing.T) {
	cmd := backend.NewCmd(exec.Command("sh", "-c", `printf 'hello\nworld\n'`), nil)
	out, err := runProbeWithTimeout(cmd, 5*time.Second)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "hello\nworld" {
		t.Fatalf("output = %q, want \"hello\\nworld\"", got)
	}
}

func TestRunProbeWithTimeout_KillsOnTimeout(t *testing.T) {
	cmd := backend.NewCmd(exec.Command("sh", "-c", "sleep 30"), nil)
	start := time.Now()
	if _, err := runProbeWithTimeout(cmd, 150*time.Millisecond); err == nil {
		t.Fatalf("expected a timeout error, got nil")
	}
	// The kill must happen promptly, not after the full sleep.
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took %v, expected it to fire near 150ms", elapsed)
	}
}

// stubGHScript emulates the net output of the `gh` calls prProbeScript makes:
// `gh auth status` succeeds and `gh pr list ... --jq '<STATE> <number>'` echoes
// the lines in $GH_FAKE_PRLIST. `gh pr view <n>` mirrors which path called it:
// the open path requests statusCheckRollup, so the stub reports state OPEN; the
// closed fallback requests only number,state,url,title, so it reports MERGED.
// That lets a test prove which branch the script's awk classification took.
// `gh repo view --json defaultBranchRef --jq ...` reports $GH_FAKE_DEFAULT_BRANCH
// (default "main"), the default-branch determination's gh fallback — the test
// repos have no origin remote, so the script's local origin/HEAD lookup misses and
// this fallback is what the issue-#217 skip is exercised through.
const stubGHScript = `#!/bin/sh
case "$1" in
  auth) exit 0 ;;
  repo) printf '%s\n' "${GH_FAKE_DEFAULT_BRANCH:-main}" ; exit 0 ;;
  pr)
    case "$2" in
      list) cat "$GH_FAKE_PRLIST" 2>/dev/null ; exit 0 ;;
      view)
        case "$*" in *"ship: true"*)
          # A ship-session lookup by URL: real gh applies the --jq, which tags
          # the object with "ship": true.
          printf '{"ship":true,"number":7,"state":"%s","url":"%s","title":"x"}\n' "${GH_FAKE_SHIP_STATE:-OPEN}" "$3"
          exit 0 ;;
        esac
        state=MERGED
        case "$*" in *statusCheckRollup*) state=OPEN ;; esac
        printf '{"number":%s,"state":"%s","url":"https://example.test/%s","title":"x"}\n' "$3" "$state" "$3"
        exit 0 ;;
    esac ;;
esac
exit 0
`

// stubTmuxScript stands in for tmux so the probe's ship-session listing is
// hermetic (never the developer's real tmux server): `tmux list-sessions`
// prints $TMUX_FAKE_SHIPS, one @fleet_ship value per session.
const stubTmuxScript = `#!/bin/sh
[ "$1" = list-sessions ] && [ -n "$TMUX_FAKE_SHIPS" ] && cat "$TMUX_FAKE_SHIPS"
exit 0
`

// writeProbeStubs installs the gh stub (ghScript) and the tmux stub into bin.
func writeProbeStubs(t *testing.T, bin, ghScript string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(ghScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(stubTmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
}

// setSymbolicRef writes a symbolic ref in dir (e.g. refs/remotes/origin/HEAD ->
// refs/remotes/origin/main, the marker `git clone` writes). git stores it as-is,
// so no real remote or fetch is needed to emulate a freshly-cloned repo.
func setSymbolicRef(t *testing.T, dir, name, target string) {
	t.Helper()
	c := exec.Command("git", "symbolic-ref", name, target)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git symbolic-ref %s %s: %v\n%s", name, target, err, out)
	}
}

func gitInitOnBranch(t *testing.T, dir, branch string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
	for _, args := range [][]string{
		{"init", "-q"},
		{"checkout", "-q", "-b", branch},
		{"commit", "-q", "--allow-empty", "-m", "init"},
	} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = dir, env
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// TestPRProbeScript_AlwaysExitsZero runs the real prProbeScript (with a stubbed
// gh) over a multi-repo workspace whose repos have no open PR. It guards the QA
// regression on issue #203: the no-PR path must exit 0 so probePRStatus treats a
// completed probe as authoritative (clearing or setting the tag) rather than a
// transient failure that discards stdout and freezes the prior tag. The earlier
// `[ -n "$num" ] && gh pr view …` tail left the script's exit status at 1 when the
// last repo find visited had no PR.
func TestPRProbeScript_AlwaysExitsZero(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	bin := t.TempDir()
	writeProbeStubs(t, bin, stubGHScript)
	emptyList := filepath.Join(t.TempDir(), "empty")
	closedList := filepath.Join(t.TempDir(), "closed")
	if err := os.WriteFile(emptyList, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(closedList, []byte("MERGED 210\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runScript := func(t *testing.T, prList string) (string, error) {
		// Two repos (top-level + nested subrepo), each on a no-PR branch, so the
		// last repo find traverses also has no PR — the layout that regressed.
		ws := t.TempDir()
		gitInitOnBranch(t, ws, "feat-x")
		gitInitOnBranch(t, filepath.Join(ws, "nested"), "feat-y")
		cmd := exec.Command("sh", "-c", prProbeScript)
		cmd.Dir = ws
		cmd.Env = append(os.Environ(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"GH_FAKE_PRLIST="+prList)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	t.Run("no PRs => exit 0, no output", func(t *testing.T) {
		out, err := runScript(t, emptyList)
		if err != nil {
			t.Fatalf("probe script exited non-zero on a no-PR workspace: %v\noutput: %q", err, out)
		}
		if got := parsePRProbeOutput(out); got != nil {
			t.Errorf("no-PR workspace parsed to %+v, want nil (clears the tag)", got)
		}
	})

	t.Run("closed PR => exit 0, emits the merged PR", func(t *testing.T) {
		out, err := runScript(t, closedList)
		if err != nil {
			t.Fatalf("probe script exited non-zero: %v\noutput: %q", err, out)
		}
		got := parsePRProbeOutput(out)
		if got == nil {
			t.Fatalf("closed-PR workspace parsed to nil, want a purple tag (out=%q)", out)
		}
		// One MERGED PR per repo (both repos resolve the same stub list).
		if got.GetPrSignal() != fleetgrpc.PrSignal_PR_SIGNAL_PURPLE || got.GetClosedCount() == 0 {
			t.Errorf("got %+v, want PURPLE with ClosedCount>0", got)
		}
	})

	t.Run("lowercase state still classified open (toupper)", func(t *testing.T) {
		// Defensive: if gh ever returned a non-uppercase state, the awk must still
		// classify an open PR as open rather than letting it fall through to the
		// purple closed fallback. The stub's `pr view` emits MERGED, so a fall-
		// through would wrongly surface a purple tag.
		lowerList := filepath.Join(t.TempDir(), "lower")
		if err := os.WriteFile(lowerList, []byte("open 216\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := runScript(t, lowerList)
		if err != nil {
			t.Fatalf("probe script exited non-zero: %v\noutput: %q", err, out)
		}
		got := parsePRProbeOutput(out)
		if got == nil || got.GetOpenCount() == 0 {
			t.Errorf("a lowercase \"open\" PR must take the open path (full detail), "+
				"not fall through to the purple closed fallback; got %+v (out=%q)", got, out)
		}
		if got.GetClosedCount() != 0 {
			t.Errorf("lowercase open PR wrongly classified as closed: %+v", got)
		}
	})
}

// TestPRProbeScript_SkipsDefaultBranch guards issue #217: a repo whose CURRENT
// branch is its default branch (usually main) must be excluded from the probe
// entirely. The default branch may have been the HEAD of PRs into other branches
// over its life; surfacing those long-closed PRs put a bogus purple "closed PR"
// tag on an instance merely parked on main. The skip is PER-REPO, so a nested
// subrepo is judged against its own default branch.
func TestPRProbeScript_SkipsDefaultBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	bin := t.TempDir()
	writeProbeStubs(t, bin, stubGHScript)
	// Every repo the stub reports has a single MERGED PR — so anything NOT skipped
	// surfaces a purple closed tag, and the skip is observable by its absence.
	closedList := filepath.Join(t.TempDir(), "closed")
	if err := os.WriteFile(closedList, []byte("MERGED 210\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// run executes the real probe over a freshly-built workspace; init lays out the
	// repos (relative dir -> branch) and defaultBranch is what the gh stub reports.
	run := func(t *testing.T, repos map[string]string, defaultBranch string) string {
		t.Helper()
		ws := t.TempDir()
		for rel, branch := range repos {
			dir := ws
			if rel != "." {
				dir = filepath.Join(ws, rel)
			}
			gitInitOnBranch(t, dir, branch)
		}
		cmd := exec.Command("sh", "-c", prProbeScript)
		cmd.Dir = ws
		cmd.Env = append(os.Environ(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"GH_FAKE_PRLIST="+closedList,
			"GH_FAKE_DEFAULT_BRANCH="+defaultBranch)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("probe script exited non-zero: %v\noutput: %q", err, out)
		}
		return string(out)
	}

	t.Run("on default branch => skipped, no tag", func(t *testing.T) {
		out := run(t, map[string]string{".": "main"}, "main")
		if got := parsePRProbeOutput(out); got != nil {
			t.Errorf("instance parked on the default branch parsed to %+v, want nil (no tag); out=%q", got, out)
		}
	})

	t.Run("on feature branch => closed PR still surfaces", func(t *testing.T) {
		out := run(t, map[string]string{".": "feature"}, "main")
		got := parsePRProbeOutput(out)
		if got == nil {
			t.Fatalf("feature branch with a closed PR parsed to nil, want a purple tag; out=%q", out)
		}
		if got.GetPrSignal() != fleetgrpc.PrSignal_PR_SIGNAL_PURPLE {
			t.Errorf("got %+v, want PURPLE", got)
		}
	})

	t.Run("per-repo: subrepo on default skipped, top-level feature kept", func(t *testing.T) {
		// Top-level on a feature branch (kept) + a subrepo on the default branch
		// (skipped). Only the top-level emits, so exactly one repo's closed PR
		// shows — proving the default-branch test is applied per-repo, not globally.
		out := run(t, map[string]string{".": "feature", "nested": "main"}, "main")
		got := parsePRProbeOutput(out)
		if got == nil {
			t.Fatalf("top-level feature branch parsed to nil, want a purple tag; out=%q", out)
		}
		if got.GetClosedCount() != 1 {
			t.Errorf("ClosedCount = %d, want 1 (subrepo on its default branch skipped); out=%q",
				got.GetClosedCount(), out)
		}
	})
}

// TestPRProbeScript_SkipsDefaultBranch_LocalOriginHead covers the production-
// dominant arm of the issue-#217 skip: a cloned repo has refs/remotes/origin/HEAD
// set, so the probe resolves the default branch from that LOCAL ref without a gh
// round-trip. The gh stub here fails `repo view`, so the fallback can't supply a
// default — any skip must come from the local ref alone. This guards the
// `git symbolic-ref --short` output shape plus the `${default#origin/}` strip,
// which the no-remote tests above never exercise (they fall through to gh).
func TestPRProbeScript_SkipsDefaultBranch_LocalOriginHead(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	// gh stub whose `repo view` FAILS: the default-branch fallback is unavailable,
	// so a skip proves the local origin/HEAD ref drove it. `pr list` still reports a
	// merged PR, so a repo that is NOT skipped surfaces a (wrong) purple tag.
	const ghNoRepoView = `#!/bin/sh
case "$1" in
  auth) exit 0 ;;
  repo) exit 1 ;;
  pr)
    case "$2" in
      list) cat "$GH_FAKE_PRLIST" 2>/dev/null ; exit 0 ;;
      view) printf '{"number":%s,"state":"MERGED","url":"https://example.test/%s","title":"x"}\n' "$3" "$3" ; exit 0 ;;
    esac ;;
esac
exit 0
`
	bin := t.TempDir()
	writeProbeStubs(t, bin, ghNoRepoView)
	closedList := filepath.Join(t.TempDir(), "closed")
	if err := os.WriteFile(closedList, []byte("MERGED 210\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// run builds a repo on `main` and runs the real probe; when withOriginHead is
	// set it first writes origin/HEAD -> origin/main, emulating a fresh clone.
	run := func(t *testing.T, withOriginHead bool) string {
		t.Helper()
		ws := t.TempDir()
		gitInitOnBranch(t, ws, "main")
		if withOriginHead {
			setSymbolicRef(t, ws, "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
		}
		cmd := exec.Command("sh", "-c", prProbeScript)
		cmd.Dir = ws
		cmd.Env = append(os.Environ(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"GH_FAKE_PRLIST="+closedList)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("probe script exited non-zero: %v\noutput: %q", err, out)
		}
		return string(out)
	}

	t.Run("local origin/HEAD alone drives the skip", func(t *testing.T) {
		out := run(t, true)
		if got := parsePRProbeOutput(out); got != nil {
			t.Errorf("default branch resolved via local origin/HEAD parsed to %+v, want nil — "+
				"the local ref must drive the skip with no gh fallback; out=%q", got, out)
		}
	})

	t.Run("negative control: no origin/HEAD and no gh fallback => not skipped", func(t *testing.T) {
		// Same repo on main, but without the local ref: the lookup misses AND the gh
		// fallback fails, so the default branch is NOT recognised and its closed PR
		// surfaces. This proves the skip above came from the local ref, not elsewhere.
		out := run(t, false)
		got := parsePRProbeOutput(out)
		if got == nil {
			t.Fatalf("with no default-branch signal the repo should not be skipped, want a purple tag; out=%q", out)
		}
		if got.GetPrSignal() != fleetgrpc.PrSignal_PR_SIGNAL_PURPLE {
			t.Errorf("got %+v, want PURPLE (repo not skipped)", got)
		}
	})
}

func TestClassifyCheck(t *testing.T) {
	tests := []struct {
		name string
		c    ghCheck
		want checkResult
	}{
		{"checkrun success", ghCheck{Status: "COMPLETED", Conclusion: "SUCCESS"}, checkPass},
		{"checkrun neutral", ghCheck{Status: "COMPLETED", Conclusion: "NEUTRAL"}, checkPass},
		{"checkrun skipped", ghCheck{Status: "COMPLETED", Conclusion: "SKIPPED"}, checkPass},
		{"checkrun failure", ghCheck{Status: "COMPLETED", Conclusion: "FAILURE"}, checkFail},
		{"checkrun timed_out", ghCheck{Status: "COMPLETED", Conclusion: "TIMED_OUT"}, checkFail},
		{"checkrun action_required", ghCheck{Status: "COMPLETED", Conclusion: "ACTION_REQUIRED"}, checkFail},
		{"checkrun in_progress", ghCheck{Status: "IN_PROGRESS"}, checkPending},
		{"checkrun queued", ghCheck{Status: "QUEUED"}, checkPending},
		{"checkrun completed no conclusion", ghCheck{Status: "COMPLETED"}, checkPending},
		{"statuscontext success", ghCheck{State: "SUCCESS"}, checkPass},
		{"statuscontext pending", ghCheck{State: "PENDING"}, checkPending},
		{"statuscontext expected", ghCheck{State: "EXPECTED"}, checkPending},
		{"statuscontext failure", ghCheck{State: "FAILURE"}, checkFail},
		{"statuscontext error", ghCheck{State: "ERROR"}, checkFail},
		{"empty", ghCheck{}, checkPending},
		{"lowercase success", ghCheck{Status: "completed", Conclusion: "success"}, checkPass},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyCheck(tt.c); got != tt.want {
				t.Errorf("classifyCheck(%+v) = %d, want %d", tt.c, got, tt.want)
			}
		})
	}
}

func passCheck() ghCheck { return ghCheck{Status: "COMPLETED", Conclusion: "SUCCESS"} }
func failCheck() ghCheck { return ghCheck{Status: "COMPLETED", Conclusion: "FAILURE"} }
func pendCheck() ghCheck { return ghCheck{Status: "IN_PROGRESS"} }

func TestAggregatePRStatus_Empty(t *testing.T) {
	if got := aggregatePRStatus(nil); got != nil {
		t.Errorf("aggregatePRStatus(nil) = %+v, want nil", got)
	}
	if got := aggregatePRStatus([]ghPR{}); got != nil {
		t.Errorf("aggregatePRStatus([]) = %+v, want nil", got)
	}
}

func TestAggregatePRStatus(t *testing.T) {
	tests := []struct {
		name string
		prs  []ghPR

		wantOpen     int32
		wantPRSig    fleetgrpc.PrSignal
		wantReview   fleetgrpc.PrReviewState
		wantPassed   int32
		wantTotal    int32
		wantCheckSig fleetgrpc.PrSignal
	}{
		{
			name: "single clean all-green approved",
			prs: []ghPR{{
				State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "APPROVED",
				StatusCheckRollup: []ghCheck{passCheck(), passCheck(), passCheck()},
			}},
			wantOpen: 1, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_APPROVED,
			wantPassed: 3, wantTotal: 3, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
		},
		{
			name: "open with pending checks not yet clean -> yellow PR, yellow checks",
			prs: []ghPR{{
				State: "OPEN", MergeStateStatus: "BLOCKED", ReviewDecision: "REVIEW_REQUIRED",
				StatusCheckRollup: []ghCheck{passCheck(), pendCheck()},
			}},
			// Not CLEAN (checks still running) => PR indicator yellow, not green.
			wantOpen: 1, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_YELLOW,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_PENDING,
			wantPassed: 1, wantTotal: 2, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_YELLOW,
		},
		{
			name: "changes requested -> red PR + red review even if checks pass",
			prs: []ghPR{{
				State: "OPEN", MergeStateStatus: "BLOCKED", ReviewDecision: "CHANGES_REQUESTED",
				StatusCheckRollup: []ghCheck{passCheck()},
			}},
			wantOpen: 1, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_RED,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_CHANGES_REQUESTED,
			wantPassed: 1, wantTotal: 1, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
		},
		{
			name: "check failure -> red PR + red checks",
			prs: []ghPR{{
				State: "OPEN", MergeStateStatus: "UNSTABLE", ReviewDecision: "APPROVED",
				StatusCheckRollup: []ghCheck{passCheck(), failCheck()},
			}},
			wantOpen: 1, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_RED,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_APPROVED,
			wantPassed: 1, wantTotal: 2, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_RED,
		},
		{
			name: "conflicting (dirty) but no failures -> yellow PR",
			prs: []ghPR{{
				State: "OPEN", MergeStateStatus: "DIRTY", ReviewDecision: "",
				StatusCheckRollup: []ghCheck{passCheck()},
			}},
			wantOpen: 1, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_YELLOW,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_PENDING,
			wantPassed: 1, wantTotal: 1, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
		},
		{
			name: "three PRs summed, one failing -> PRx3 red, checks summed red",
			prs: []ghPR{
				{State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "APPROVED",
					StatusCheckRollup: []ghCheck{passCheck(), passCheck()}},
				{State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "",
					StatusCheckRollup: []ghCheck{passCheck()}},
				{State: "OPEN", MergeStateStatus: "UNSTABLE", ReviewDecision: "",
					StatusCheckRollup: []ghCheck{failCheck(), passCheck()}},
			},
			wantOpen: 3, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_RED,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_PENDING,
			wantPassed: 4, wantTotal: 5, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_RED,
		},
		{
			name: "two PRs both clean, one with a pending check -> green PR, yellow checks",
			prs: []ghPR{
				{State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "",
					StatusCheckRollup: []ghCheck{passCheck()}},
				{State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "",
					StatusCheckRollup: []ghCheck{pendCheck()}},
			},
			// PR signal (all CLEAN) and checks signal (a pending check) are
			// computed independently.
			wantOpen: 2, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_PENDING,
			wantPassed: 1, wantTotal: 2, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_YELLOW,
		},
		{
			name: "no checks at all -> green checks, total 0",
			prs: []ghPR{{
				State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "APPROVED",
			}},
			wantOpen: 1, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_APPROVED,
			wantPassed: 0, wantTotal: 0, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
		},
		{
			name: "changes requested wins over another PR's approval",
			prs: []ghPR{
				{State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "APPROVED",
					StatusCheckRollup: []ghCheck{passCheck()}},
				{State: "OPEN", MergeStateStatus: "BLOCKED", ReviewDecision: "CHANGES_REQUESTED",
					StatusCheckRollup: []ghCheck{passCheck()}},
			},
			wantOpen: 2, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_RED,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_CHANGES_REQUESTED,
			wantPassed: 2, wantTotal: 2, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
		},
		{
			name: "every PR approved -> Accepted",
			prs: []ghPR{
				{State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "APPROVED",
					StatusCheckRollup: []ghCheck{passCheck()}},
				{State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "APPROVED",
					StatusCheckRollup: []ghCheck{passCheck()}},
			},
			wantOpen: 2, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_APPROVED,
			wantPassed: 2, wantTotal: 2, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
		},
		{
			name: "one approved, one still under review -> Under Review (not all approved)",
			prs: []ghPR{
				{State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "APPROVED",
					StatusCheckRollup: []ghCheck{passCheck()}},
				{State: "OPEN", MergeStateStatus: "BLOCKED", ReviewDecision: "REVIEW_REQUIRED",
					StatusCheckRollup: []ghCheck{passCheck()}},
			},
			wantOpen: 2, wantPRSig: fleetgrpc.PrSignal_PR_SIGNAL_YELLOW,
			wantReview: fleetgrpc.PrReviewState_PR_REVIEW_STATE_PENDING,
			wantPassed: 2, wantTotal: 2, wantCheckSig: fleetgrpc.PrSignal_PR_SIGNAL_GREEN,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := aggregatePRStatus(tt.prs)
			if got == nil {
				t.Fatalf("aggregatePRStatus returned nil")
			}
			if got.GetOpenCount() != tt.wantOpen {
				t.Errorf("OpenCount = %d, want %d", got.GetOpenCount(), tt.wantOpen)
			}
			if got.GetPrSignal() != tt.wantPRSig {
				t.Errorf("PrSignal = %v, want %v", got.GetPrSignal(), tt.wantPRSig)
			}
			if got.GetReview() != tt.wantReview {
				t.Errorf("Review = %v, want %v", got.GetReview(), tt.wantReview)
			}
			if got.GetChecksPassed() != tt.wantPassed {
				t.Errorf("ChecksPassed = %d, want %d", got.GetChecksPassed(), tt.wantPassed)
			}
			if got.GetChecksTotal() != tt.wantTotal {
				t.Errorf("ChecksTotal = %d, want %d", got.GetChecksTotal(), tt.wantTotal)
			}
			if got.GetChecksSignal() != tt.wantCheckSig {
				t.Errorf("ChecksSignal = %v, want %v", got.GetChecksSignal(), tt.wantCheckSig)
			}
		})
	}
}

// Each open PR carries its own status, so a client can tell the PRs of a
// multi-PR branch apart: the aggregate is only their sum.
func TestAggregatePRStatus_EachPRHasItsOwn(t *testing.T) {
	got := aggregatePRStatus([]ghPR{
		{Number: 1, State: "OPEN", MergeStateStatus: "CLEAN", ReviewDecision: "APPROVED", StatusCheckRollup: []ghCheck{passCheck(), passCheck()}},
		{Number: 2, State: "OPEN", MergeStateStatus: "BLOCKED", ReviewDecision: "CHANGES_REQUESTED", StatusCheckRollup: []ghCheck{passCheck(), failCheck()}},
		{Number: 3, State: "OPEN", MergeStateStatus: "BLOCKED", ReviewDecision: "REVIEW_REQUIRED", StatusCheckRollup: []ghCheck{pendCheck()}},
	})
	want := []struct {
		signal, checks fleetgrpc.PrSignal
		review         fleetgrpc.PrReviewState
		passed, total  int32
	}{
		{fleetgrpc.PrSignal_PR_SIGNAL_GREEN, fleetgrpc.PrSignal_PR_SIGNAL_GREEN, fleetgrpc.PrReviewState_PR_REVIEW_STATE_APPROVED, 2, 2},
		{fleetgrpc.PrSignal_PR_SIGNAL_RED, fleetgrpc.PrSignal_PR_SIGNAL_RED, fleetgrpc.PrReviewState_PR_REVIEW_STATE_CHANGES_REQUESTED, 1, 2},
		{fleetgrpc.PrSignal_PR_SIGNAL_YELLOW, fleetgrpc.PrSignal_PR_SIGNAL_YELLOW, fleetgrpc.PrReviewState_PR_REVIEW_STATE_PENDING, 0, 1},
	}
	if len(got.GetPrs()) != len(want) {
		t.Fatalf("len(Prs) = %d, want %d", len(got.GetPrs()), len(want))
	}
	for i, w := range want {
		r := got.GetPrs()[i]
		if r.GetSignal() != w.signal || r.GetChecksSignal() != w.checks || r.GetReview() != w.review || r.GetChecksPassed() != w.passed || r.GetChecksTotal() != w.total {
			t.Errorf("Prs[%d] = %v %v %v %d/%d, want %v %v %v %d/%d", i, r.GetSignal(), r.GetChecksSignal(), r.GetReview(), r.GetChecksPassed(), r.GetChecksTotal(), w.signal, w.checks, w.review, w.passed, w.total)
		}
	}
	// The sum: red (a failure), rejected, 3 of 5.
	if got.GetPrSignal() != fleetgrpc.PrSignal_PR_SIGNAL_RED || got.GetReview() != fleetgrpc.PrReviewState_PR_REVIEW_STATE_CHANGES_REQUESTED || got.GetChecksPassed() != 3 || got.GetChecksTotal() != 5 {
		t.Errorf("aggregate = %v %v %d/%d", got.GetPrSignal(), got.GetReview(), got.GetChecksPassed(), got.GetChecksTotal())
	}
}

func TestParsePRProbeOutput_Sentinels(t *testing.T) {
	if got := parsePRProbeOutput("FLEET_NO_GH\n"); got != nil {
		t.Errorf("no-gh sentinel = %+v, want nil", got)
	}
	if got := parsePRProbeOutput("FLEET_NO_AUTH\n"); got != nil {
		t.Errorf("no-auth sentinel = %+v, want nil", got)
	}
	if got := parsePRProbeOutput(""); got != nil {
		t.Errorf("empty output = %+v, want nil", got)
	}
	if got := parsePRProbeOutput("\n  \n"); got != nil {
		t.Errorf("blank output = %+v, want nil", got)
	}
}

func TestParsePRProbeOutput_SentinelStringInsideJSONIsNotDegrade(t *testing.T) {
	// A check name (or branch, title, …) that coincidentally contains a sentinel
	// string must NOT silently disable the probe — the real output is a JSON
	// object, so only a leading sentinel counts as "degrade".
	out := `{"number":3,"state":"OPEN","mergeStateStatus":"UNSTABLE","reviewDecision":"","statusCheckRollup":[{"name":"FLEET_NO_GH-smoke","status":"COMPLETED","conclusion":"SUCCESS"}]}`
	got := parsePRProbeOutput(out)
	if got == nil {
		t.Fatalf("parsePRProbeOutput degraded to nil on a sentinel substring inside JSON")
	}
	if got.GetOpenCount() != 1 {
		t.Errorf("OpenCount = %d, want 1", got.GetOpenCount())
	}
}

func TestParsePRProbeOutput_ConcatenatedObjects(t *testing.T) {
	// Two `gh pr view --json` objects concatenated (workspace repo + a subrepo):
	// one approved all-green PR and one failing-check PR. The second is
	// pretty-printed to prove whitespace between objects doesn't matter.
	out := `{"number":12,"state":"OPEN","mergeStateStatus":"CLEAN","reviewDecision":"APPROVED","statusCheckRollup":[{"status":"COMPLETED","conclusion":"SUCCESS"}]}
{
  "number": 7,
  "state": "OPEN",
  "mergeStateStatus": "UNSTABLE",
  "reviewDecision": "",
  "statusCheckRollup": [
    {"status": "COMPLETED", "conclusion": "FAILURE"},
    {"state": "SUCCESS"}
  ]
}
`
	got := parsePRProbeOutput(out)
	if got == nil {
		t.Fatalf("parsePRProbeOutput returned nil")
	}
	if got.GetOpenCount() != 2 {
		t.Errorf("OpenCount = %d, want 2", got.GetOpenCount())
	}
	if got.GetPrSignal() != fleetgrpc.PrSignal_PR_SIGNAL_RED {
		t.Errorf("PrSignal = %v, want RED", got.GetPrSignal())
	}
	if got.GetChecksPassed() != 2 || got.GetChecksTotal() != 3 {
		t.Errorf("checks = %d/%d, want 2/3", got.GetChecksPassed(), got.GetChecksTotal())
	}
	if got.GetChecksSignal() != fleetgrpc.PrSignal_PR_SIGNAL_RED {
		t.Errorf("ChecksSignal = %v, want RED", got.GetChecksSignal())
	}
}

func TestParsePRProbeOutput_Empty(t *testing.T) {
	// No PRs at all => the script emits nothing => nil (the branch never had a PR).
	if got := parsePRProbeOutput(""); got != nil {
		t.Errorf("empty output = %+v, want nil", got)
	}
}

func TestParsePRProbeOutput_ClosedPersistsPurple(t *testing.T) {
	// A branch whose only PR is closed/merged keeps a persistent purple tag (issue
	// #203) rather than vanishing — open_count 0, closed_count > 0, the closed PR
	// kept as a ref so the tag stays clickable.
	for _, tc := range []struct {
		name, state string
	}{
		{"closed", "CLOSED"},
		{"merged", "MERGED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := `{"number":1,"state":"` + tc.state + `","url":"https://example.test/pr/1","title":"old work"}`
			got := parsePRProbeOutput(out)
			if got == nil {
				t.Fatalf("%s-only output = nil, want a purple tag", tc.state)
			}
			if got.GetOpenCount() != 0 {
				t.Errorf("OpenCount = %d, want 0", got.GetOpenCount())
			}
			if got.GetClosedCount() != 1 {
				t.Errorf("ClosedCount = %d, want 1", got.GetClosedCount())
			}
			if got.GetPrSignal() != fleetgrpc.PrSignal_PR_SIGNAL_PURPLE {
				t.Errorf("PrSignal = %v, want PURPLE", got.GetPrSignal())
			}
			if n := len(got.GetPrs()); n != 1 {
				t.Fatalf("len(Prs) = %d, want 1 (kept clickable)", n)
			}
			if got.GetPrs()[0].GetNumber() != 1 {
				t.Errorf("Prs[0].Number = %d, want 1", got.GetPrs()[0].GetNumber())
			}
			if got.GetPrs()[0].GetSignal() != fleetgrpc.PrSignal_PR_SIGNAL_PURPLE {
				t.Errorf("Prs[0].Signal = %v, want PURPLE", got.GetPrs()[0].GetSignal())
			}
		})
	}
}

func TestParsePRProbeOutput_OpenWinsOverClosed(t *testing.T) {
	// An open PR (workspace repo) and a closed one (a subrepo) => the open status
	// wins; the closed one neither shows nor inflates closed_count.
	closed := `{"number":1,"state":"CLOSED","url":"https://example.test/pr/1","title":"old"}`
	open := `{"number":2,"state":"OPEN","mergeStateStatus":"CLEAN","reviewDecision":"APPROVED","statusCheckRollup":[{"status":"COMPLETED","conclusion":"SUCCESS"}]}`
	got := parsePRProbeOutput(closed + "\n" + open + "\n")
	if got == nil {
		t.Fatalf("parsePRProbeOutput returned nil, want one open PR")
	}
	if got.GetOpenCount() != 1 {
		t.Errorf("OpenCount = %d, want 1", got.GetOpenCount())
	}
	if got.GetClosedCount() != 0 {
		t.Errorf("ClosedCount = %d, want 0 (open takes priority)", got.GetClosedCount())
	}
	if got.GetPrSignal() != fleetgrpc.PrSignal_PR_SIGNAL_GREEN {
		t.Errorf("PrSignal = %v, want GREEN (the open PR)", got.GetPrSignal())
	}
}

// TestPRProbeScript_ReportsShipSessions: every ship session's PR is looked up by
// the URL in its @fleet_ship option — even on the default branch, which the
// branch scan skips — once per distinct URL, and comes back as a ship ref that
// leaves the auto tag's counts alone.
func TestPRProbeScript_ReportsShipSessions(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	bin := t.TempDir()
	writeProbeStubs(t, bin, stubGHScript)
	dir := t.TempDir()
	ships := filepath.Join(dir, "ships")
	// Two sessions ship the same PR, and one ordinary session has no option.
	const url = "https://github.com/o/r/pull/7"
	if err := os.WriteFile(ships, []byte(url+"\n\n"+url+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	gitInitOnBranch(t, ws, "main")
	cmd := exec.Command("sh", "-c", prProbeScript)
	cmd.Dir = ws
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GH_FAKE_PRLIST="+filepath.Join(dir, "none"),
		"TMUX_FAKE_SHIPS="+ships,
		"GH_FAKE_SHIP_STATE=MERGED")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("probe script exited non-zero: %v\noutput: %q", err, out)
	}
	got := parsePRProbeOutput(string(out))
	if got == nil {
		t.Fatalf("ship session parsed to nil (out=%q)", out)
	}
	if got.GetOpenCount() != 0 || got.GetClosedCount() != 0 || len(got.GetPrs()) != 0 {
		t.Errorf("a ship lookup must not feed the auto tag: %+v", got)
	}
	if n := len(got.GetShips()); n != 1 {
		t.Fatalf("len(Ships) = %d, want 1 (one lookup per distinct URL); out=%q", n, out)
	}
	if s := got.GetShips()[0]; s.GetUrl() != url || s.GetState() != fleetgrpc.PrState_PR_STATE_MERGED {
		t.Errorf("ship = %+v, want %s MERGED", s, url)
	}
}

// TestParsePRProbeOutput_ShipsRideAlongBranchPRs: ship objects are split off
// from the branch's PRs, so an open branch PR keeps its tag and the shipped PR
// keeps its state.
func TestParsePRProbeOutput_ShipsRideAlongBranchPRs(t *testing.T) {
	out := `{"number":3,"state":"OPEN","mergeStateStatus":"CLEAN","reviewDecision":"APPROVED","url":"https://example.test/3","title":"open"}
{"ship":true,"number":9,"state":"MERGED","url":"https://example.test/9","title":"shipped"}`
	got := parsePRProbeOutput(out)
	if got == nil {
		t.Fatal("parsePRProbeOutput returned nil")
	}
	if got.GetOpenCount() != 1 || got.GetClosedCount() != 0 {
		t.Errorf("counts = open %d closed %d, want 1/0", got.GetOpenCount(), got.GetClosedCount())
	}
	if len(got.GetPrs()) != 1 || got.GetPrs()[0].GetState() != fleetgrpc.PrState_PR_STATE_OPEN {
		t.Errorf("Prs = %+v, want the one OPEN PR", got.GetPrs())
	}
	if len(got.GetShips()) != 1 || got.GetShips()[0].GetNumber() != 9 ||
		got.GetShips()[0].GetState() != fleetgrpc.PrState_PR_STATE_MERGED {
		t.Errorf("Ships = %+v, want PR 9 MERGED", got.GetShips())
	}
}
