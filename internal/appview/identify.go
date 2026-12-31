package appview

import (
	_ "embed"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Facts stays with the inspector. Env is a set of names, never values.
// Procs is nil until docker top has been tried.
type Facts struct {
	Image    string
	Argv     []string
	Env      map[string]bool
	Procs    [][]string
	Kube     bool
	AppLabel string // app.kubernetes.io/name
	Ports    []int
}

type Result struct {
	Product, Kind, Runtime string
	NeedTop                bool
}

//go:embed catalogue.json
var catalogueJSON []byte

type product struct {
	ID, Kind, Family, Runtime                string
	Repos, Programs, Clients, Procs, Markers []string
	Ports                                    []int
}

type catalogue struct {
	Wrappers []string
	Products []product
	Runtimes []struct {
		ID       string
		Programs []string
	}
}

// The fleet binary also serves commands that never inspect an application.
var products = sync.OnceValue(func() *catalogue {
	var c catalogue
	if err := json.Unmarshal(catalogueJSON, &c); err != nil {
		panic(err)
	}
	for i := range c.Products {
		if c.Products[i].Family == "" {
			c.Products[i].Family = c.Products[i].ID
		}
	}
	return &c
})

// ValidCorrection accepts the panel's types and catalogue products. A
// blank pair restores detection. Web servers may also act as proxies.
func ValidCorrection(kind, id string) bool {
	switch kind {
	case "":
		return id == ""
	case "service", "web", "worker", "job", "database", "cache", "queue", "proxy", "search",
		"storage", "identity", "observability", "collector", "mail", "admin":
	default:
		return false
	}
	if id == "" {
		return true
	}
	if id == "opentelemetry" {
		id = "otel-collector"
	}
	for _, p := range products().Products {
		if id == p.ID {
			return kind == p.Kind || kind == "proxy" && p.Kind == "web"
		}
	}
	return false
}

func matches(pattern, word string) bool {
	if !strings.Contains(pattern, "*") {
		return pattern == word
	}
	ok, _ := path.Match(pattern, word)
	return ok
}

// Match whole repository components, preferring a qualified name over its
// shorter suffix (supabase/postgres before postgres) and a literal over a glob.
func matchRepo(image string) *product {
	if image == "" || strings.HasPrefix(image, "sha256:") {
		return nil
	}
	image, _, _ = strings.Cut(strings.ToLower(image), "@")
	if i := strings.LastIndexByte(image, ':'); i > strings.LastIndexByte(image, '/') {
		image = image[:i]
	}
	if host, rest, ok := strings.Cut(image, "/"); ok && (strings.ContainsAny(host, ".:") || host == "localhost") {
		image = rest
	}
	if !strings.Contains(image, "/") {
		image = "library/" + image
	}
	leaf := path.Base(image)
	qualified := path.Base(path.Dir(image)) + "/" + leaf
	var best *product
	score := 0
	c := products()
	for i := range c.Products {
		p := &c.Products[i]
		for _, pattern := range p.Repos {
			// The table names either an image or publisher/image.
			name, priority := leaf, 1
			if strings.Contains(pattern, "/") {
				name, priority = qualified, 3
			}
			if !strings.Contains(pattern, "*") {
				priority++
			}
			if priority > score && matches(pattern, name) {
				best, score = p, priority
			}
		}
	}
	return best
}

var (
	versioned = regexp.MustCompile(`^(python|php|php-fpm|node|java|ruby|postgres|pypy)[0-9][0-9.]*$`)
	shells    = []string{"sh", "bash", "ash", "dash", "zsh", "busybox"}
	// Keep quoted text together, so 'echo "error; postgres ..."' runs echo.
	shellWord = regexp.MustCompile(`(?:[^\s;|&'"\\]+|"(?:[^"\\]|\\.)*"|'[^']*'|\\.)+|[;|&\n]`)
)

func programName(cmd string) string {
	b := strings.TrimSuffix(path.Base(cmd), ":")
	if m := versioned.FindStringSubmatch(b); m != nil {
		return m[1]
	}
	return b
}

// Only executable positions are evidence. A --traces_exporter flag, an
// argument pointing at Kafka's directory or an env assignment is not.
func serverProgram(cmd string) *product {
	if strings.HasPrefix(cmd, "-") {
		return nil
	}
	name := programName(cmd)
	if after, ok := strings.CutPrefix(cmd, "/opt/bitnami/scripts/"); ok {
		if app, _, ok := strings.Cut(after, "/"); ok {
			return matchRepo(app)
		}
	}
	c := products()
	for i := range c.Products {
		p := &c.Products[i]
		for _, pattern := range p.Programs {
			if strings.Contains(pattern, "/") {
				if cmd == pattern || strings.HasSuffix(pattern, "/") && strings.Contains(cmd, pattern) {
					return p
				}
			} else if matches(pattern, name) {
				return p
			}
		}
	}
	return nil
}

// Unwrap init processes, entrypoints and sh -c. A flags-only override leaves
// the image's default program in charge. Never evaluate shell expressions.
func programs(argv []string, depth int) []string {
	for len(argv) > 0 && depth < 5 {
		cmd := argv[0]
		argv = argv[1:]
		name := programName(cmd)
		switch {
		case strings.HasPrefix(cmd, "-"):
			return nil
		case slices.Contains(shells, name):
			for len(argv) > 0 && strings.HasPrefix(argv[0], "-") {
				flag := argv[0]
				argv = argv[1:]
				if !strings.HasPrefix(flag, "--") && strings.Contains(flag, "c") && len(argv) > 0 {
					return shellPrograms(argv[0], depth+1)
				}
			}
			if len(argv) == 0 {
				return []string{cmd}
			}
		case strings.Contains(name, "entrypoint"):
			continue
		case slices.Contains(products().Wrappers, name):
			if strings.HasPrefix(name, "wait-for") || name == "dockerize" || name == "doppler" || name == "infisical" {
				if i := slices.Index(argv, "--"); i >= 0 {
					argv = argv[i+1:]
					continue
				}
			}
			if (name == "gosu" || name == "su-exec" || name == "timeout") && len(argv) > 0 {
				argv = argv[1:]
			}
			for len(argv) > 0 && (strings.HasPrefix(argv[0], "-") || strings.Contains(argv[0], "=")) {
				option := argv[0]
				argv = argv[1:]
				if name == "opentelemetry-instrument" && strings.HasPrefix(option, "--") && !strings.Contains(option, "=") && len(argv) > 0 {
					argv = argv[1:]
				}
			}
		default:
			return []string{cmd}
		}
	}
	return nil
}

func shellPrograms(script string, depth int) []string {
	var out, words []string
	comment := false
	for _, word := range shellWord.FindAllString(script+"\n", -1) {
		if word == "\n" {
			comment = false
		}
		if comment || strings.HasPrefix(word, "#") {
			comment = true
			continue
		}
		if len(word) == 1 && strings.ContainsAny(word, ";|&\n") {
			out = append(out, programs(words, depth)...)
			words = words[:0]
			continue
		}
		if len(words) == 0 {
			switch word {
			case "until", "while", "if", "then", "do", "else", "!", "(", "{", "time", "command", "sudo":
				continue
			}
			if strings.Contains(word, "=") && !strings.HasPrefix(word, "-") {
				continue
			}
		}
		words = append(words, strings.Trim(word, `"'`))
	}
	return out
}

func identified(p *product) Result {
	return Result{Kind: p.Kind, Product: p.ID}
}

// Custom builds carry the web server as their runtime instead of a product.
func webRuntime(id string) bool {
	return id != "" && slices.ContainsFunc(products().Products, func(p product) bool {
		return p.ID == id && p.Kind == "web"
	})
}

func identify(f Facts) Result {
	c := products()
	repo := matchRepo(f.Image)
	progs := programs(f.Argv, 0)
	var client *product
	var runtime string
	for _, cmd := range progs {
		if server := serverProgram(cmd); server != nil {
			if repo != nil && repo.Family == server.Family {
				return identified(repo)
			}
			// A site built FROM nginx is still the user's own service.
			if server.Kind == "web" {
				return Result{Kind: "service", Runtime: server.ID}
			}
			return identified(server)
		}
		name := programName(cmd)
		for i := range c.Products {
			if p := &c.Products[i]; slices.Contains(p.Clients, name) {
				client = p
			}
		}
		for _, r := range c.Runtimes {
			if slices.Contains(r.Programs, name) {
				runtime = r.ID
			}
		}
	}
	if runtime != "" {
		// Some products run under an interpreter themselves (Adminer uses
		// PHP). Require the expected one before trusting their repository.
		if repo != nil && repo.Runtime == runtime {
			return identified(repo)
		}
		return Result{Kind: "service", Runtime: runtime}
	}
	if client != nil {
		return Result{Kind: "job", Product: client.ID}
	}
	if repo != nil {
		if len(progs) == 0 || len(repo.Programs) == 0 {
			return identified(repo)
		}
		last := programName(progs[len(progs)-1])
		if strings.HasSuffix(last, ".sh") || last == "sleep" || last == "true" || slices.Contains(shells, last) {
			return confirm(f, repo, true)
		}
		return identified(repo)
	}
	// The Kubernetes API usually omits the image's entrypoint. A matching
	// product label and container port together can identify a custom build.
	if f.Kube && len(progs) == 0 {
		if p := matchRepo(f.AppLabel); p != nil {
			for _, port := range p.Ports {
				if slices.Contains(f.Ports, port) {
					return identified(p)
				}
			}
		}
	}
	for i := range c.Products {
		p := &c.Products[i]
		for _, marker := range p.Markers {
			if f.Env[marker] {
				return confirm(f, p, false)
			}
		}
	}
	return Result{Kind: "service"}
}

// A script on a database image may run a server or just a backup. Inherited
// environment names alone never prove a product, even in a renamed image.
func confirm(f Facts, candidate *product, fromRepo bool) Result {
	if f.Procs == nil {
		return Result{Kind: "service", NeedTop: !f.Kube}
	}
	for _, args := range f.Procs {
		if len(args) == 0 {
			continue
		}
		if p := serverProgram(args[0]); p != nil {
			if fromRepo && candidate.Family == p.Family {
				return identified(candidate)
			}
			return identified(p)
		}
		// RabbitMQ's executable is the Erlang VM. A path to its code
		// distinguishes it from other Erlang applications.
		if programName(args[0]) == "beam.smp" {
			for _, part := range candidate.Procs {
				if strings.Contains(strings.Join(args, " "), part) {
					return identified(candidate)
				}
			}
		}
	}
	if fromRepo {
		return Result{Kind: "job", Product: candidate.ID}
	}
	return Result{Kind: "service"}
}
