package appview

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/devmeta"
)

func TestDockerCheckoutMoved(t *testing.T) {
	base := t.TempDir()
	old, moved := filepath.Join(base, "original"), filepath.Join(base, "renamed")
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	// Docker's inspect result still reports the old host path for a
	// bind mount, even though the instance sees the renamed directory.
	self := dockerInspect{}
	self.ID = "self"
	self.Config.Labels = map[string]string{devmeta.LocalFolderLabel: old}
	self.Mounts = []dockerMount{{Type: "bind", Source: old, Destination: moved}}
	s := dockerScope{workspace: moved, recorded: CheckoutAt(moved)}
	s.setSelf(&self)
	s.checkWorkspace(nil)
	for _, path := range []string{old, moved} {
		c := dockerSummary{}
		c.ID = path
		c.Mounts = []dockerMount{{Type: "bind", Source: filepath.Join(path, "db")}}
		if s.includes(c) != (path == moved) {
			t.Errorf("matched a checkout by its old path, mount %s", path)
		}
	}
	s.recorded = CheckoutAt(base)
	s.setSelf(&self)
	if s.checkout == base {
		t.Error("used a host directory with no matching workspace mount")
	}
	alias := filepath.Join(base, "link")
	if err := os.Symlink(moved, alias); err != nil {
		t.Fatal(err)
	}
	self.Config.Labels[devmeta.LocalFolderLabel] = alias
	self.Mounts[0].Source = moved
	s.recorded = CheckoutAt(alias)
	s.setSelf(&self)
	if s.checkout != moved || s.movedFrom != "" {
		t.Error("treated a symlink to the checkout as a workspace move")
	}
}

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
	// One workspace uses identical host and in-container paths. The
	// second instance still uses that same in-container path.
	self.Mounts[0].Source = root
	s.setSelf(&self)
	s.checkWorkspace([]dockerSummary{peer, db})
	if s.includes(db) {
		t.Error("treated the shared internal path as a unique host path")
	}
}

func TestSharedComposeMountsDependencyFromAnotherCheckout(t *testing.T) {
	// The API in B uses a config from A. This must not give A access to
	// either the API or the database, even though the API binds its file.
	a, b := t.TempDir(), t.TempDir()
	file := writeCompose(t, b, `services:
  api:
    volumes: ["/host/a/config:/config:ro"]
  db: {}
`)
	instance := func(id, dest string) dockerSummary {
		c := dockerSummary{Labels: map[string]string{devmeta.LocalFolderLabel: "/host/" + id}}
		c.ID = id
		c.Mounts = []dockerMount{{Type: "bind", Source: "/host/" + id, Destination: dest}}
		return c
	}
	service := func(name string) dockerSummary {
		c := dockerSummary{Labels: map[string]string{
			dockerComposeLabel + "project": "custom", dockerComposeLabel + "service": name,
			dockerComposeLabel + "project.working_dir": b, dockerComposeLabel + "project.config_files": file,
		}}
		c.ID = name
		return c
	}
	left, right, api, db := instance("a", a), instance("b", b), service("api"), service("db")
	api.Mounts = []dockerMount{{Type: "bind", Source: "/host/a/config", Destination: "/config"}}
	for _, dir := range []string{b, "/host/b"} {
		for _, c := range []dockerSummary{api, db} {
			c.Labels[dockerComposeLabel+"project.working_dir"] = dir
			c.Labels[dockerComposeLabel+"project.config_files"] = filepath.Join(dir, filepath.Base(file))
		}
		for _, me := range []dockerSummary{left, right} {
			s := dockerScope{workspace: me.Mounts[0].Destination}
			s.setSelf(&dockerInspect{dockerMeta: me.dockerMeta})
			s.checkWorkspace([]dockerSummary{left, right, api, db})
			for _, c := range []dockerSummary{api, db} {
				if s.includes(c) != (me.ID == "b") {
					t.Errorf("project in %s, workspace %s: wrong owner for %s", dir, me.ID, c.ID)
				}
			}
		}
	}
}

func TestSharedProjectOutlivesItsDevcontainer(t *testing.T) {
	// The other instance was removed. Its app is still running with the
	// same internal path as this workspace, but a different host bind.
	inside := t.TempDir()
	file := writeCompose(t, inside, `services:
  api:
    volumes:
      - /one/compose.yaml:/config.yaml:ro
  db: {}
  tools:
    volumes:
      - type: bind
        source: /var/run/docker.sock
        target: /var/run/docker.sock
`)
	s := dockerScope{workspace: inside}
	self := dockerInspect{}
	self.ID = "dev"
	self.Mounts = []dockerMount{{Type: "bind", Source: "/one", Destination: inside}}
	s.setSelf(&self)
	service := func(project, name string) dockerSummary {
		c := dockerSummary{Labels: map[string]string{
			dockerComposeLabel + "project": project, dockerComposeLabel + "service": name,
			dockerComposeLabel + "project.working_dir": inside, dockerComposeLabel + "project.config_files": file,
		}}
		c.ID = project + "-" + name
		return c
	}
	api, db := service("other", "api"), service("other", "db")
	api.Mounts = []dockerMount{{Type: "bind", Source: "/two/compose.yaml", Destination: "/config.yaml"}}
	tools := service("local", "tools")
	tools.Mounts = []dockerMount{{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"}}
	s.checkWorkspace([]dockerSummary{api, db, tools})
	if s.includes(api) || s.includes(db) {
		t.Error("adopted the old project when the other devcontainer disappeared")
	}
	if !s.includes(tools) {
		t.Error("excluded a local service with an unrelated bind declared in its Compose file")
	}
	// The bind-bearing service goes first during compose down. That
	// cannot make the database ours, even for a single update.
	s.checkWorkspace([]dockerSummary{db, tools})
	if s.includes(db) {
		t.Error("adopted the old database during teardown")
	}
}
