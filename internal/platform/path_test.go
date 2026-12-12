package platform

import (
	"os"
	"runtime"
	"testing"
)

func TestWithDirsAppendsOnlyWhatsMissing(t *testing.T) {
	dirs := macToolDirs("/Users/me")
	for path, want := range map[string]string{
		"/usr/bin:/bin": "/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin:/Users/me/.docker/bin:/Users/me/.orbstack/bin:/Users/me/.rd/bin",
		"/opt/homebrew/bin:/usr/local/bin:/usr/bin": "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/Users/me/.docker/bin:/Users/me/.orbstack/bin:/Users/me/.rd/bin",
		"": "/opt/homebrew/bin:/usr/local/bin:/Users/me/.docker/bin:/Users/me/.orbstack/bin:/Users/me/.rd/bin",
	} {
		if got := withDirs(path, dirs); got != want {
			t.Errorf("withDirs(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestAddToolDirsIsForMacOS(t *testing.T) {
	t.Setenv("PATH", "/usr/bin")
	AddToolDirs()
	if changed := os.Getenv("PATH") != "/usr/bin"; changed != (runtime.GOOS == "darwin") {
		t.Errorf("PATH is %q on %s", os.Getenv("PATH"), runtime.GOOS)
	}
}
