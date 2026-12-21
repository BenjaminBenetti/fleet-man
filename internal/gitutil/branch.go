package gitutil

import (
	"context"
	"os/exec"
	"strings"
)

// BranchName returns the checked-out branch for a workspace, or "" when the
// workspace is not on a named branch. ctx bounds the git call. A root daemon
// reads a checkout it handed to an instance's user too (checkoutTrustArgs).
func BranchName(ctx context.Context, workspaceDir string) string {
	if workspaceDir == "" {
		return ""
	}

	if _, err := exec.LookPath("git"); err != nil {
		return ""
	}

	args := append(checkoutTrustArgs(workspaceDir), "-C", workspaceDir, "rev-parse", "--abbrev-ref", "HEAD")
	output, err := exec.CommandContext(ctx, "git", args...).Output()
	if err != nil {
		return ""
	}

	branch := strings.TrimSpace(string(output))
	if branch == "" || branch == "HEAD" {
		return ""
	}

	return branch
}
