package deps

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseOSReleaseFindsTheFamily(t *testing.T) {
	cases := map[string]struct {
		release string
		want    Family
	}{
		"ubuntu":     {`NAME="Ubuntu"` + "\nID=ubuntu\nID_LIKE=debian\nPRETTY_NAME=\"Ubuntu 24.04.3 LTS\"", FamilyDebian},
		"debian":     {"ID=debian\nPRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"", FamilyDebian},
		"mint":       {"ID=linuxmint\nID_LIKE=\"ubuntu debian\"", FamilyDebian},
		"pop":        {"ID=pop\nID_LIKE=\"ubuntu debian\"", FamilyDebian},
		"fedora":     {"ID=fedora\nPRETTY_NAME=\"Fedora Linux 44 (Workstation Edition)\"", FamilyFedora},
		"nobara":     {"ID=nobara\nID_LIKE=fedora", FamilyFedora},
		"rocky":      {"ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"", FamilyRHEL},
		"centos":     {"ID=\"centos\"\nID_LIKE=\"rhel fedora\"", FamilyRHEL},
		"arch":       {"ID=arch", FamilyArch},
		"manjaro":    {"ID=manjaro\nID_LIKE=arch", FamilyArch},
		"endeavour":  {"ID=endeavouros\nID_LIKE=arch", FamilyArch},
		"tumbleweed": {"ID=\"opensuse-tumbleweed\"\nID_LIKE=\"opensuse suse\"", FamilySUSE},
		"sles":       {"ID=\"sles\"\nID_LIKE=\"suse\"", FamilySUSE},
		"alpine":     {"ID=alpine", FamilyNone},
		"empty":      {"", FamilyNone},
	}
	for name, c := range cases {
		if got := parseOSRelease(strings.NewReader(c.release)).Family; got != c.want {
			t.Errorf("%s: family %q, want %q", name, got, c.want)
		}
	}
	sys := parseOSRelease(strings.NewReader("ID=ubuntu\nID_LIKE=debian\nPRETTY_NAME=\"Ubuntu 24.04.3 LTS\""))
	if sys.ID != "ubuntu" || sys.Name != "Ubuntu 24.04.3 LTS" || len(sys.Like) != 1 || sys.Like[0] != "debian" {
		t.Errorf("parsed %+v", sys)
	}
}

// stubSystem makes DetectSystem read release and find only the binaries
// named in onPath.
func stubSystem(t *testing.T, release string, onPath ...string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "os-release")
	if err := os.WriteFile(path, []byte(release), 0o644); err != nil {
		t.Fatal(err)
	}
	oldPath, oldLook := osReleasePath, lookPath
	osReleasePath = path
	lookPath = func(file string) (string, error) {
		for _, p := range onPath {
			if p == file {
				return "/usr/bin/" + file, nil
			}
		}
		return "", errors.New("not found")
	}
	t.Cleanup(func() { osReleasePath, lookPath = oldPath, oldLook })
}

func TestDetectSystemNeedsThePackageManager(t *testing.T) {
	stubSystem(t, "ID=ubuntu\nID_LIKE=debian", "apt-get")
	if got := DetectSystem().Family; got != FamilyDebian {
		t.Errorf("with apt-get: family %q, want debian", got)
	}
	stubSystem(t, "ID=ubuntu\nID_LIKE=debian")
	if got := DetectSystem().Family; got != FamilyNone {
		t.Errorf("without apt-get: family %q, want none", got)
	}
}
