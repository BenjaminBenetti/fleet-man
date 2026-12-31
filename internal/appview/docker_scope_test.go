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

func TestDockerComposeCheckoutEvidence(t *testing.T) {
	// Both instances run "docker compose -p ... up" from the same path
	// inside. Only web has a bind. The database must still be running on
	// the right map, not guessed from the file as a missing service.
	const root = "/workspaces/shop"
	s := dockerScope{workspace: root}
	self := dockerInspect{}
	self.ID = "self"
	self.Mounts = []dockerMount{{Type: "bind", Source: "/one", Destination: root}}
	s.setSelf(&self)
	peer := dockerSummary{Labels: map[string]string{devmeta.LocalFolderLabel: "/two"}}
	peer.ID = "peer"
	peer.Mounts = []dockerMount{{Type: "bind", Source: "/two", Destination: root}}
	service := func(project, name, bind string) dockerSummary {
		c := dockerSummary{Labels: map[string]string{
			dockerComposeLabel + "project": project, dockerComposeLabel + "service": name,
			dockerComposeLabel + "project.working_dir":  root + "/apps",
			dockerComposeLabel + "project.config_files": root + "/apps/compose.yaml",
		}}
		c.ID = project + "-" + name
		if bind != "" {
			c.Mounts = []dockerMount{{Type: "bind", Source: bind}}
		}
		return c
	}
	web, db := service("custom", "web", "/one/data"), service("custom", "db", "")
	other, otherDB := service("different", "web", "/two/data"), service("different", "db", "")
	changed := service("custom", "cache", "")
	changed.Labels[dockerComposeLabel+"project.config_files"] = root + "/apps/alt.yaml"
	s.checkWorkspace([]dockerSummary{peer, db, web, other, otherDB, changed})
	if !s.includes(web) || !s.includes(db) || s.includes(other) || s.includes(otherDB) || s.includes(changed) {
		t.Error("failed to distinguish two projects sharing the same workspace path")
	}
	// Revalidate before an action. Neither a stale bind nor a project
	// with conflicting checkout binds can grant access to the database.
	for _, all := range [][]dockerSummary{
		{peer, db},
		{peer, web, db, service("custom", "foreign", "/two/data")},
	} {
		now := s
		now.checkWorkspace(all)
		if now.includes(db) || !s.includes(db) {
			t.Error("wrong scope after losing checkout evidence")
		}
	}
}
