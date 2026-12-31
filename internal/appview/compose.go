package appview

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"gopkg.in/yaml.v3"
)

// Read just the declarations. Running compose config on a discovered file
// could fetch a remote include, run a credential helper or expand secrets.
type declaration struct {
	Image    string
	Profiles []string
	Ports    []uint32
	Depends  map[string]string // service -> condition
	Replicas uint32
	// Only for comparing a shared-engine bind with the workspace file.
	// Host paths must never be saved in service history.
	binds map[string]string
}

type composeService struct {
	Image    string
	Profiles []string
	Ports    []yaml.Node
	Volumes  []yaml.Node
	Expose   []string
	Depends  yaml.Node `yaml:"depends_on"`
	Scale    string
	Deploy   struct{ Replicas string }
}

var composeName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,254}$`)

func parseCompose(data []byte, services map[string]declaration) error {
	// A truncated file or bare "services:" can be an edit in progress.
	// An override may omit services, and an explicit empty map is valid.
	var file *struct{ Services yaml.Node }
	var entries map[string]composeService
	if yaml.Unmarshal(data, &file) != nil || file == nil ||
		!file.Services.IsZero() && (file.Services.Decode(&entries) != nil || entries == nil) {
		return errors.New("could not read Compose declarations")
	}
	for name, raw := range entries {
		if !composeName.MatchString(name) {
			continue
		}
		d := services[name]
		if raw.Image != "" && !strings.ContainsAny(raw.Image, "$ \t\n") {
			d.Image = plainText(raw.Image)
		}
		if n, err := strconv.ParseUint(cmp.Or(raw.Deploy.Replicas, raw.Scale), 10, 32); err == nil {
			d.Replicas = uint32(n)
		}
		for _, volume := range raw.Volumes {
			var mount struct{ Source, Target string }
			if volume.Kind == yaml.MappingNode {
				if volume.Decode(&mount) != nil {
					continue
				}
			} else {
				mount.Source, mount.Target, _ = strings.Cut(volume.Value, ":")
				mount.Target, _, _ = strings.Cut(mount.Target, ":")
			}
			if filepath.IsAbs(mount.Target) {
				if d.binds == nil {
					d.binds = make(map[string]string)
				}
				d.binds[mount.Target] = mount.Source
			}
		}
		for _, profile := range raw.Profiles {
			if composeName.MatchString(profile) {
				d.Profiles = append(d.Profiles, profile)
			}
		}
		if d.Depends == nil {
			d.Depends = make(map[string]string)
		}
		var short []string
		var long map[string]struct{ Condition string }
		if raw.Depends.Decode(&short) == nil {
			for _, dep := range short {
				if composeName.MatchString(dep) {
					d.Depends[dep] = ""
				}
			}
		} else if raw.Depends.Decode(&long) == nil {
			for dep, spec := range long {
				if !composeName.MatchString(dep) {
					continue
				}
				d.Depends[dep] = ""
				if spec.Condition == "service_completed_successfully" {
					d.Depends[dep] = spec.Condition
				}
			}
		}
		for _, port := range raw.Ports {
			var spec struct{ Target string }
			if port.Kind == yaml.MappingNode {
				_ = port.Decode(&spec)
			} else {
				spec.Target = port.Value[strings.LastIndex(port.Value, ":")+1:]
			}
			raw.Expose = append(raw.Expose, spec.Target)
		}
		for _, value := range raw.Expose {
			port, _, _ := strings.Cut(value, "/")
			first, last, interval := strings.Cut(port, "-")
			start, err := strconv.ParseUint(first, 10, 16)
			if err != nil || start == 0 {
				continue
			}
			end := start
			if interval {
				end, err = strconv.ParseUint(last, 10, 16)
				if err != nil {
					continue
				}
			}
			for n := start; n <= end && len(d.Ports) < maxNodePorts; n++ {
				d.Ports = append(d.Ports, uint32(n))
			}
		}
		slices.Sort(d.Ports)
		d.Ports = slices.Compact(d.Ports)
		services[name] = d
	}
	return nil
}

// On the daemon host and on shared engines a label is not authority to
// inspect arbitrary files. os.Root confines symlinks as well as "..".
func readCompose(root, path string, into map[string]declaration) (exists bool, err error) {
	if !filepath.IsAbs(path) {
		return false, nil
	}
	if root == "" {
		root = filepath.Dir(path)
	} else if !filepath.IsAbs(root) || root == "/" {
		return false, nil
	}
	name, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(name) {
		return false, nil
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		return false, nil
	}
	defer base.Close()
	f, err := base.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false, nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false, nil
	}
	const maxCompose = 2 << 20
	data, err := io.ReadAll(io.LimitReader(f, maxCompose+1))
	if err != nil || len(data) > maxCompose {
		return true, errors.New("could not read Compose file")
	}
	return true, parseCompose(data, into)
}

// A project may have several overrides, including short-lived ones created
// by the devcontainer CLI. Retain precedence, ignoring paths that vanished.
func declarations(root string, paths []string) ([]string, map[string]declaration, bool) {
	var files []string
	services := make(map[string]declaration)
	ok := true
	for _, path := range paths {
		if len(files) >= 32 || path == "-" || !filepath.IsAbs(path) || len(path) > 4096 || plainText(path) != path {
			continue
		}
		path = filepath.Clean(path)
		if slices.Contains(files, path) {
			continue
		}
		if exists, err := readCompose(root, path, services); exists {
			files = append(files, path)
			ok = ok && err == nil
		}
	}
	return files, services, ok
}

func findCompose(ctx context.Context, workspace string, canStart bool) []*fleetgrpc.AppComposeFile {
	if workspace == "" || workspace == "/" {
		return nil
	}
	var found []*fleetgrpc.AppComposeFile
	visited := 0
	_ = filepath.WalkDir(workspace, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil || visited >= 30000 || len(found) >= 24 {
			return fs.SkipAll
		}
		visited++
		if err != nil {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != workspace && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "target") {
				return fs.SkipDir
			}
			return nil
		}
		switch name {
		case "compose.yml", "compose.yaml", "docker-compose.yml", "docker-compose.yaml":
		default:
			return nil
		}
		services := make(map[string]declaration)
		if exists, err := readCompose(workspace, path, services); err != nil || !exists || len(services) == 0 {
			return nil
		}
		rel, err := filepath.Rel(workspace, path)
		if err != nil || plainText(rel) != rel {
			return nil
		}
		file := &fleetgrpc.AppComposeFile{Path: rel, CanStart: canStart}
		for service := range services {
			file.Services = append(file.Services, service)
		}
		slices.Sort(file.Services)
		found = append(found, file)
		return nil
	})
	return found
}

// composeStart is only installed for an explicit action in the instance.
// Neither the file names nor the service come from the RPC.
func (e engineUpdate) composeStart(root, dir, project string, files []string, service string) target {
	return target{Action: func(ctx context.Context, action string) error {
		if service == "" && action != "start-file" || service != "" && action != "start" {
			return errors.New("unsupported Compose action")
		}
		valid, services, ok := declarations(root, files)
		_, declared := services[service]
		if !ok || len(valid) == 0 || !slices.Equal(valid, files) || service != "" && !declared {
			return errors.New("the Compose file changed, check the application again")
		}
		if e.api == nil {
			return errors.New("the container engine is unavailable, reconnect to the instance")
		}
		var args []string
		for _, path := range files {
			args = append(args, "-f", path)
		}
		name := project
		if e.Engine == "shared" {
			// Only an explicit start may run config. A .env, an override
			// or the file itself can change which project up would replace.
			if name == "" {
				var config struct{ Name string }
				data, err := composeCommand(ctx, dir, e.api.socket, append(args, "config", "--format", "json")...).Output()
				if err != nil || json.Unmarshal(data, &config) != nil || !composeName.MatchString(config.Name) {
					return errors.New("could not check the project name, check docker compose config in the instance")
				}
				name = config.Name
			}
			if err := e.checkComposeProject(ctx, name); err != nil {
				return err
			}
		}
		if name != "" {
			args = append(args, "--project-name", name)
		}
		args = append(args, "up", "-d")
		if service != "" {
			args = append(args, service)
		}
		if err := composeCommand(ctx, dir, e.api.socket, args...).Run(); err != nil {
			return errors.New("could not start the service, check docker compose in the instance")
		}
		return nil
	}}
}

// Compose locates existing containers by project name across the engine,
// even when they were created in another directory. Recheck at click time.
func (e engineUpdate) checkComposeProject(ctx context.Context, name string) error {
	var all []dockerSummary
	if e.sharedScope == nil || e.api.get(ctx, "/containers/json?all=1", &all) != nil ||
		!slices.ContainsFunc(all, func(c dockerSummary) bool { return c.ID == e.sharedScope.self }) {
		return errors.New("could not check the Compose project, reconnect to the instance")
	}
	now := *e.sharedScope
	now.checkWorkspace(all)
	if now.project == name {
		return errors.New("this project runs the devcontainer, choose a different Compose project name")
	}
	for _, c := range all {
		if c.Labels[dockerComposeLabel+"project"] == name && (!now.includes(c) || c.hidden() || c.Labels[tapLabel] != "") {
			return errors.New("this Compose project name is already in use outside the app, choose a different name")
		}
	}
	return nil
}

func composeCommand(ctx context.Context, dir, socket string, args ...string) *exec.Cmd {
	command := []string{"compose"}
	if socket != "" {
		command = []string{"--host", "unix://" + socket, "compose"}
	}
	cmd := exec.CommandContext(ctx, "docker", append(command, args...)...)
	cmd.Dir = dir
	// The plugin is a child of the CLI. Cancel both if the viewer leaves.
	protectChild(cmd)
	return cmd
}
