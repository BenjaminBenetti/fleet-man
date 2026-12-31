package appview

import (
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/devmeta"
)

func TestDockerCheckoutPaths(t *testing.T) {
	// The second bind shadows the first one at the workspace. A project
	// can be started by the host or from any subdirectory in the instance.
	s := dockerScope{workspace: "/workspaces/shop"}
	self := dockerInspect{}
	self.ID = "dev"
	self.Mounts = []dockerMount{
		{Type: "bind", Source: "/shared", Destination: "/workspaces"},
		{Type: "bind", Source: "/moved/shop", Destination: "/workspaces/shop"},
	}
	s.setSelf(&self)
	peer := dockerSummary{Labels: map[string]string{devmeta.LocalFolderLabel: "/moved/shop/examples"}}
	peer.ID = "other"
	peer.Mounts = []dockerMount{{Type: "bind", Source: "/moved/shop/examples", Destination: "/workspaces/shop/examples"}}
	s.checkWorkspace([]dockerSummary{peer})
	for _, tc := range []struct {
		dir, bind string
		want      bool
	}{
		{"/workspaces/shop/infra", "", true},
		{"/moved/shop/infra", "", true},
		{"/moved/shop-other", "", false},
		{"", "/moved/shop/data", true},
		{"", "/shared/shop/data", false},
		{"/workspaces/shop/examples/api", "", false},
		{"", "/moved/shop/examples/data", false},
		{"/workspaces/shop/infra", "/moved/shop/examples/file", false},
	} {
		other := dockerSummary{Labels: map[string]string{dockerComposeLabel + "project.working_dir": tc.dir}}
		other.Mounts = []dockerMount{{Type: "bind", Source: tc.bind}}
		if s.includes(other) != tc.want {
			t.Errorf("dir=%q, bind=%q: want included=%v", tc.dir, tc.bind, tc.want)
		}
	}
	if s.workspacePath("/shared/shop/compose.yml") != "/shared/shop/compose.yml" {
		t.Error("translated a path through the shadowed mount")
	}
}
