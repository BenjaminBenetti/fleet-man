package gitutil

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// setRunsAsRoot makes checkoutTrustArgs answer as root's daemon, or an
// ordinary user's, for the length of the test, whoever runs it.
func setRunsAsRoot(t *testing.T, root bool) {
	t.Helper()
	old := runsAsRoot
	runsAsRoot = func() bool { return root }
	t.Cleanup(func() { runsAsRoot = old })
}

func TestCheckoutTrustArgsNameOnlyTheCheckoutAndOnlyForRoot(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	setRunsAsRoot(t, false)
	if got := checkoutTrustArgs(dir); got != nil {
		t.Fatalf("an ordinary user's daemon got %q, want no arguments", got)
	}

	setRunsAsRoot(t, true)
	if got, want := checkoutTrustArgs(dir), []string{"-c", "safe.directory=" + dir}; !slices.Equal(got, want) {
		t.Fatalf("checkoutTrustArgs = %q, want %q", got, want)
	}
	if got := checkoutTrustArgs(""); got != nil {
		t.Fatalf("no workspace got %q, want no arguments", got)
	}
}

func TestCheckoutTrustArgsNameALinkedCheckoutBothWays(t *testing.T) {
	target, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(target, "link")
	real := filepath.Join(target, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	setRunsAsRoot(t, true)

	want := []string{"-c", "safe.directory=" + link, "-c", "safe.directory=" + real}
	if got := checkoutTrustArgs(link); !slices.Equal(got, want) {
		t.Fatalf("checkoutTrustArgs = %q, want %q", got, want)
	}
}

// The case the arguments exist for, with a real git: root reading the branch
// of a checkout that belongs to an instance's user.
func TestBranchNameReadsACheckoutAnotherUserOwns(t *testing.T) {
	requireGit(t)
	if os.Geteuid() != 0 {
		t.Skip("giving a checkout to another user needs root")
	}
	repo := initCommittedRepo(t)
	runGit(t, repo, "checkout", "-b", "feature/handed-over")
	err := filepath.WalkDir(repo, func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(name, 4242, 4343)
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := BranchName(context.Background(), repo); got != "feature/handed-over" {
		t.Fatalf("BranchName() = %q, want %q", got, "feature/handed-over")
	}

	// Without the arguments git refuses the checkout: the reason they exist.
	setRunsAsRoot(t, false)
	if got := BranchName(context.Background(), repo); got != "" {
		t.Fatalf("BranchName() without the trust arguments = %q, want git to refuse", got)
	}
}
