//go:build !linux

package electron

// SandboxArgs are the arguments Electron needs where Chromium's sandbox cannot
// start: none here.
func SandboxArgs() []string { return nil }
