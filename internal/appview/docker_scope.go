package appview

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/BenjaminBenetti/fleet-man/internal/devmeta"
)

const dockerComposeLabel = "com.docker.compose."

var dockerID = regexp.MustCompile("^[0-9a-f]{12,64}$")

// Checkout identifies the daemon's workspace across a local bind mount.
// The filesystem identity is only used in the helper, never on the map.
type Checkout struct {
	Path          string
	Device, Inode uint64
}

// CheckoutAt returns the identity of an existing workspace directory.
func CheckoutAt(path string) *Checkout {
	if !filepath.IsAbs(path) || filepath.Clean(path) == "/" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return nil
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return &Checkout{filepath.Clean(path), uint64(st.Dev), st.Ino}
}

// WorkspaceMount resolves the recorded checkout on the daemon's engine.
// A privileged retry must never walk a directory chosen by the user helper.
func WorkspaceMount(ctx context.Context, id, checkout string) string {
	if !dockerID.MatchString(id) || !filepath.IsAbs(checkout) {
		return ""
	}
	socket := dockerSocket()
	if socket == "" {
		return ""
	}
	api := newDockerAPI(socket)
	defer api.client.CloseIdleConnections()
	var me dockerMeta
	if api.ping(ctx) != nil || api.get(ctx, "/containers/"+id+"/json", &me) != nil ||
		!dockerID.MatchString(me.ID) || !strings.HasPrefix(me.ID, id) {
		return ""
	}
	for _, m := range me.Mounts {
		if m.Type == "bind" && filepath.Clean(m.Source) == filepath.Clean(checkout) &&
			filepath.IsAbs(m.Destination) && filepath.Clean(m.Destination) != "/" {
			return filepath.Clean(m.Destination)
		}
	}
	return ""
}

// The devcontainer backend supplies the actual id. The hostname mount
// can belong to a sibling in network_mode: service:..., so use it only
// when there is no Docker id (e.g. a Coder workspace).
func dockerSelfID(config Config) string {
	if dockerID.MatchString(config.ContainerID) {
		return config.ContainerID
	}
	if !config.Host && !config.Private {
		if f, err := os.Open("/proc/self/mountinfo"); err == nil {
			defer f.Close()
			return dockerMountID(f)
		}
	}
	return ""
}

func dockerMountID(r io.Reader) string {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 || f[4] != "/etc/hostname" {
			continue
		}
		dir := filepath.Dir(f[3])
		if filepath.Base(dir) == "userdata" {
			dir = filepath.Dir(dir)
		}
		if id := filepath.Base(dir); len(id) == 64 && dockerID.MatchString(id) {
			return id
		}
	}
	return ""
}

type dockerMount struct{ Type, Source, Destination string }
type dockerNetwork struct {
	NetworkID                    string
	Aliases, DNSNames            []string
	IPAddress, GlobalIPv6Address string
	IPAMConfig                   struct{ IPv4Address, IPv6Address string }
}
type dockerBinding struct{ HostIP, HostPort string }
type dockerMeta struct {
	ID              string
	Mounts          []dockerMount
	NetworkSettings struct {
		Networks map[string]dockerNetwork
		Ports    map[string][]dockerBinding
	}
}

// The list, unlike inspect, lets us decide whether the container is ours
// without fetching its environment or querying its processes.
type dockerSummary struct {
	dockerMeta
	Names  []string
	Labels map[string]string
	Image  string
	State  string
}

type dockerScope struct {
	rootless bool
	nsenter  string

	forwardSibling                    func(context.Context, string, func(uint32)) error
	host, shared, shell, localPorts   bool
	ambiguous, unmatched              bool
	self, project, service, workspace string
	projectDir, shellSocket           string
	networkOwner                      string
	recorded                          *Checkout
	checkout, movedFrom               string
	otherCheckouts, otherWorkspaces   []string
	projects                          map[composeOrigin]bool
	networks                          map[string]dockerNetwork
}

// Docker paths are absolute. A textual prefix would also match a checkout
// called "shop-old" next to "shop". Never accept / as a workspace.
func dockerUnder(path, root string) bool {
	if !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return false
	}
	root, path = filepath.Clean(root), filepath.Clean(path)
	return root != "/" && (path == root || strings.HasPrefix(path, root+"/"))
}

func (s *dockerScope) setSelf(self *dockerInspect) {
	s.shared, s.self = true, self.ID
	s.project = self.Config.Labels[dockerComposeLabel+"project"]
	s.projectDir = self.Config.Labels[dockerComposeLabel+"project.working_dir"]
	if !validProjectDir(s.projectDir) {
		// A relative directory or the filesystem root identifies no
		// particular checkout, even when both containers report it.
		s.projectDir = ""
	}
	s.service = self.Config.Labels[dockerComposeLabel+"service"]
	if self.Config.Labels[devmeta.CloneImageLabel] != "" {
		// A clone runs outside Compose. The original project's siblings
		// still belong to the source, even when both use the same socket.
		s.project, s.projectDir, s.service = "", "", ""
	}
	s.localPorts = !s.host && self.HostConfig.NetworkMode == "host"
	s.networkOwner = ""
	if id, ok := strings.CutPrefix(self.HostConfig.NetworkMode, "container:"); ok && len(id) == 64 && dockerID.MatchString(id) {
		s.networkOwner = id
	}
	s.networks = self.NetworkSettings.Networks
	// A mount at the workspace hides its parent's contents. Only the
	// innermost mount can identify this checkout, even if it's a volume.
	s.checkout, s.movedFrom = "", ""
	var destination string
	for _, m := range self.Mounts {
		if dir := filepath.Clean(m.Destination); dockerUnder(s.workspace, dir) && len(dir) > len(destination) {
			destination, s.checkout = dir, m.checkout(s.workspace)
		}
	}
	// Docker keeps reporting the original bind source after a rename.
	// Require both the original label and the same live directory.
	// Merely using a symlink or a translated host path isn't a move.
	old := self.Config.Labels[devmeta.LocalFolderLabel]
	if r := s.recorded; r != nil && !s.host && old != "" && s.checkout == old && old != r.Path {
		if here := CheckoutAt(s.workspace); here != nil && here.Device == r.Device && here.Inode == r.Inode {
			s.movedFrom, s.checkout = s.checkout, r.Path
		}
	}
}

// In network_mode: service:db, Docker lists the instance's attachments
// on db. Use its networks only after establishing ownership independently.
// Never inspect a container just because the workspace joined its network.
func (s dockerScope) instanceNetworks(all []dockerSummary, direct map[string]dockerNetwork) map[string]dockerNetwork {
	if s.networkOwner == "" {
		return direct
	}
	for _, c := range all {
		if c.ID == s.networkOwner && c.State == "running" && s.includes(c) && !c.hidden() && c.Labels[tapLabel] == "" {
			return c.NetworkSettings.Networks
		}
	}
	return nil
}

func (m dockerMount) checkout(workspace string) string {
	if m.Type == "bind" && filepath.IsAbs(m.Source) && dockerUnder(workspace, m.Destination) {
		if rel, err := filepath.Rel(m.Destination, workspace); err == nil {
			return filepath.Join(m.Source, rel)
		}
	}
	return ""
}

// The name can come from -p. Require the same directory and files too,
// including the order of overrides, before sharing checkout evidence.
type composeOrigin struct{ name, dir, files string }

func validProjectDir(dir string) bool {
	return filepath.IsAbs(dir) && filepath.Clean(dir) != "/"
}

func (c dockerSummary) origin() (composeOrigin, bool) {
	l := c.Labels
	o := composeOrigin{l[dockerComposeLabel+"project"], l[dockerComposeLabel+"project.working_dir"], l[dockerComposeLabel+"project.config_files"]}
	return o, composeName.MatchString(o.name) && composeName.MatchString(l[dockerComposeLabel+"service"]) &&
		validProjectDir(o.dir) && o.files != "" && o.files != "-"
}

// Compose started inside a devcontainer records its internal path.
// Two different checkouts can have exactly the same path there.
func (s *dockerScope) checkWorkspace(all []dockerSummary) {
	s.ambiguous, s.unmatched = false, false
	s.otherCheckouts, s.otherWorkspaces = nil, nil
	previous := s.projects
	s.projects = nil
	if !s.shared || s.host || !filepath.IsAbs(s.workspace) {
		return
	}
	if s.movedFrom != "" {
		s.otherCheckouts = append(s.otherCheckouts, s.movedFrom)
	}
	for _, c := range all {
		folder, dev := c.Labels[devmeta.LocalFolderLabel]
		if !dev || c.ID == s.self {
			continue
		}
		s.otherCheckouts = append(s.otherCheckouts, folder)
		for _, m := range c.Mounts {
			inside := m.Destination
			if m.Type == "bind" && dockerUnder(folder, m.Source) {
				rel, _ := filepath.Rel(m.Source, folder)
				inside = filepath.Join(inside, rel)
			} else if !dockerUnder(s.workspace, inside) {
				continue
			}
			s.otherWorkspaces = append(s.otherWorkspaces, inside)
			if dockerUnder(s.workspace, inside) {
				s.ambiguous = true
			}
		}
	}
	// Often only one service binds files from the checkout. Attribute
	// its peers only if no service points at a different checkout.
	s.projects = make(map[composeOrigin]bool)
	files := make(map[composeOrigin]map[string]declaration)
	var pending []dockerSummary
	for _, c := range all {
		key, ok := c.origin()
		if !ok || c.ID == s.self || c.hidden() || c.Labels[tapLabel] != "" {
			continue
		}
		local, foreign, localDir := s.checkoutEvidence(c)
		// A service may deliberately read a file from a neighbouring
		// workspace. Verify that exact bind in our own Compose file.
		if foreign && localDir && !s.unexplainedBind(c, key, files) {
			local, foreign = true, false
		}
		if _, known := s.projects[key]; foreign || local && !known {
			s.projects[key] = !foreign
		} else if !known && dockerUnder(key.dir, s.workspace) {
			pending = append(pending, c)
		}
	}
	// A workspace can be removed before its stack. Don't adopt a
	// disputed project mid-teardown, or trust a reused internal path
	// over a contradictory checkout bind on a fresh connection.
	for _, c := range pending {
		key, _ := c.origin()
		if _, known := s.projects[key]; known {
			continue
		}
		if local, seen := previous[key]; s.ambiguous || seen && !local || s.unexplainedBind(c, key, files) {
			s.projects[key] = false
			s.unmatched = true
		}
	}
}

func (s dockerScope) unexplainedBind(c dockerSummary, key composeOrigin, files map[composeOrigin]map[string]declaration) bool {
	for _, m := range c.Mounts {
		if m.Type != "bind" || !filepath.IsAbs(m.Source) {
			continue
		}
		if local, peer := dockerPathOwner(m.Source, s.checkout, s.otherCheckouts); !peer && (local || dockerUnder(m.Source, s.workspace)) {
			continue
		}
		// A literal, external bind (e.g. /var/run/docker.sock) can be
		// shared by many projects. Compare it without expanding variables
		// or following any paths outside our own workspace.
		if _, read := files[key]; !read {
			_, files[key], _ = declarations(s.workspace, s.composeFiles(key.dir, key.files))
		}
		if files[key][c.Labels[dockerComposeLabel+"service"]].binds[m.Destination] != m.Source {
			return true
		}
	}
	return false
}

// A checkout nested inside another one owns its own subtree. Equal
// paths shared by different instances cannot identify either instance.
func dockerPathOwner(path, ours string, others []string) (local, foreign bool) {
	local = dockerUnder(path, ours)
	for _, other := range others {
		if dockerUnder(path, other) && (!local || dockerUnder(other, ours)) {
			return false, true
		}
	}
	return local, false
}

// Compose on the daemon host records host paths in sibling labels.
// Translate only through the known workspace bind, never through arbitrary
// mounts. The in-instance reader still opens the result under os.Root.
func (s dockerScope) workspacePath(path string) string {
	if !s.shared || s.host || dockerUnder(path, s.workspace) {
		return path
	}
	if local, _ := dockerPathOwner(path, s.checkout, s.otherCheckouts); local {
		if rel, err := filepath.Rel(s.checkout, path); err == nil {
			return filepath.Join(s.workspace, rel)
		}
	}
	return path
}

func (s dockerScope) composeFiles(dir, list string) []string {
	var files []string
	for path := range strings.SplitSeq(list, ",") {
		if path == "" || path == "-" {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if filepath.IsAbs(path) {
			files = append(files, s.workspacePath(filepath.Clean(path)))
		}
	}
	return files
}

const missingComposeDir = "Fleet cannot identify the Compose project directory. Recreate the services from the project folder."

func (s dockerScope) missingProjectDir() bool {
	return s.shared && s.project != "" && s.projectDir == ""
}

func (s dockerScope) includes(c dockerSummary) bool {
	if !s.shared {
		return !s.host
	}
	if c.ID == s.self {
		return false
	}
	if _, dev := c.Labels[devmeta.LocalFolderLabel]; dev {
		return false
	}
	for _, n := range c.Names {
		if strings.HasPrefix(n, "/fleet-") && (strings.HasSuffix(n, "-aptcache") || strings.HasSuffix(n, "-imgcache") || strings.HasSuffix(n, "-buildkit")) {
			return false
		}
	}
	if s.project != "" && s.project == c.Labels[dockerComposeLabel+"project"] {
		// Different checkouts can reuse a project name. Do not accept a
		// pair of missing labels as proof of a common working directory.
		return s.projectDir != "" && s.projectDir == c.Labels[dockerComposeLabel+"project.working_dir"]
	}
	if s.host { // the daemon host may contribute Compose siblings only
		return false
	}
	if key, ok := c.origin(); ok {
		if local, known := s.projects[key]; known {
			return local
		}
	}
	// External networks are often shared by unrelated projects. A network
	// establishes reachability for forwarding, never ownership.
	local, foreign, localDir := s.checkoutEvidence(c)
	return (local || localDir) && !foreign
}

func (s dockerScope) checkoutEvidence(c dockerSummary) (local, foreign, localDir bool) {
	dir := c.Labels[dockerComposeLabel+"project.working_dir"]
	local, foreign = dockerPathOwner(dir, s.checkout, s.otherCheckouts)
	// A unique working directory in another instance outweighs a
	// dependency mounted from ours. An identical internal path proves
	// nothing, even if it happens to match a path on the host.
	if s.ambiguous && dockerUnder(dir, s.workspace) {
		local = false
	} else if inside, other := dockerPathOwner(dir, s.workspace, s.otherWorkspaces); other || foreign {
		return false, true, false
	} else {
		localDir = local || inside
	}
	for _, m := range c.Mounts {
		if m.Type == "bind" {
			mine, other := dockerPathOwner(m.Source, s.checkout, s.otherCheckouts)
			local, foreign = local || mine, foreign || other
		}
	}
	return local, foreign, localDir
}

func (c dockerSummary) hidden() bool {
	for label := range c.Labels {
		if strings.HasPrefix(label, "io.kubernetes.") || label == dockerComposeLabel+"hook" || label == dockerComposeLabel+"relay" {
			return true
		}
	}
	// A test's live database is part of the app. Its cleanup and port
	// forwarding helpers aren't. They may be shared by several instances.
	for _, role := range []string{"ryuk", "reaper", "sshd"} {
		if strings.EqualFold(c.Labels["org.testcontainers."+role], "true") {
			return true
		}
	}
	if !strings.EqualFold(c.Labels["org.testcontainers"], "true") {
		return false
	}
	if c.State == "exited" || c.State == "dead" {
		return true
	}
	for _, name := range c.Names {
		if strings.HasPrefix(name, "/testcontainers-ryuk-") || strings.HasPrefix(name, "/testcontainers-sshd-") {
			return true
		}
	}
	image, _, _ := strings.Cut(c.Image, "@")
	name, _, _ := strings.Cut(filepath.Base(image), ":")
	return filepath.Base(filepath.Dir(image)) == "testcontainers" && (name == "ryuk" || name == "sshd")
}

func (c dockerSummary) cluster() (clusterNode, bool) {
	l := c.Labels
	n := clusterNode{ID: c.ID, Running: c.State == "running", Stopped: c.State == "exited"}
	switch {
	case l["created_by.minikube.sigs.k8s.io"] == "true":
		n.Driver = "minikube"
		n.Name = l["profile.minikube.sigs.k8s.io"]
		if n.Name == "" {
			n.Name = l["name.minikube.sigs.k8s.io"]
		}
		if n.Name == "" && len(c.Names) > 0 {
			n.Name = strings.TrimPrefix(c.Names[0], "/")
		}
	case l["io.x-k8s.kind.cluster"] != "":
		n.Driver = "kind"
		n.Name = "kind-" + l["io.x-k8s.kind.cluster"]
	case l["k3d.cluster"] != "":
		n.Driver = "k3d"
		n.Name = "k3d-" + l["k3d.cluster"]
	default:
		return clusterNode{}, false
	}
	for _, net := range c.NetworkSettings.Networks {
		ips := []string{net.IPAddress, net.GlobalIPv6Address}
		// Once minikube stops, only the address reserved by Docker remains.
		// It identifies the stopped cluster, never an endpoint to contact.
		if !n.Running {
			ips = append(ips, net.IPAMConfig.IPv4Address, net.IPAMConfig.IPv6Address)
		}
		for _, ip := range ips {
			if ip != "" {
				n.IPs = append(n.IPs, ip)
			}
		}
	}
	slices.Sort(n.IPs)
	n.IPs = slices.Compact(n.IPs)
	return n, true
}
