package gitutil

import (
	"os"
	"path/filepath"
)

// runsAsRoot reports whether this process is root. A package var so tests can
// take either path whatever user runs them. It is false on Windows, where
// os.Geteuid answers -1.
var runsAsRoot = func() bool {
	return os.Geteuid() == 0
}

// checkoutTrustArgs returns the git arguments, to go before the subcommand,
// that let a root daemon read an instance's checkout on the host.
//
// A root daemon gives a devcontainer instance's checkout to the user of its
// container (the devcontainer backend's workspace handover), and git refuses
// to open a repository that someone other than its caller owns ("detected
// dubious ownership"). Root is not exempt. So the daemon names that one
// directory as safe, for that one command: nothing is written to any git
// config, and no other repository is trusted.
//
// What this accepts is what a daemon run by an ordinary user accepts already:
// git reads the config of a checkout that the instance's user can write. The
// daemon and that user share a uid there, so git never asks.
//
// The directory is named as given and, when that differs, with its symbolic
// links resolved: older gits compare safe.directory with the path they
// discovered, letter for letter. Any other process gets no arguments.
func checkoutTrustArgs(workspaceDir string) []string {
	if !runsAsRoot() || workspaceDir == "" {
		return nil
	}
	dir, err := filepath.Abs(workspaceDir)
	if err != nil {
		return nil
	}
	args := []string{"-c", "safe.directory=" + dir}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
		args = append(args, "-c", "safe.directory="+resolved)
	}
	return args
}
