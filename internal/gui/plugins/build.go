package plugins

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// Exports are the modules that the GUI's window shares with plugins, and what
// each exports (the SDK's exports.json). A nil one lets every name through.
type Exports map[string][]string

// shared are the packages whose imports are the window's own copies, whether or
// not a plugin brought one along: there can be one React in a tree.
var shared = []string{"fleet", "react", "react-dom", "lucide-react", "zustand", "@xyflow/react", "yaml"}

// Bundle is a plugin that was built.
type Bundle struct {
	// Hash names the code.
	Hash string
	Code []byte
	Problems
	// meta is esbuild's account of it.
	meta string
}

// Problems are what a build found.
type Problems struct {
	Errors   []Problem `json:"errors"`
	Warnings []Problem `json:"warnings"`
}

// cssExport is what a bundle exports its style sheet as.
const cssExport = "__fleetCss"

// Build bundles a plugin into one module. What is wrong with it is in the
// result; the code is empty then.
func Build(p Plugin, exports Exports) Bundle {
	out := Bundle{Problems: Problems{Errors: p.Errors, Warnings: p.Warnings}}
	if len(p.Errors) > 0 {
		return out
	}
	// The real folder: esbuild names files by it, and looks for node_modules
	// from there.
	dir, err := filepath.EvalSymlinks(p.Dir)
	if err != nil {
		out.Errors = []Problem{{Text: err.Error()}}
		return out
	}
	main := filepath.Join(dir, filepath.FromSlash(p.Main))
	if _, err := os.Stat(main); err != nil {
		out.Errors = []Problem{{File: ManifestName, Line: 1, Text: fmt.Sprintf("main: %s is missing", p.Main)}}
		return out
	}
	data := api.LoaderDataURL
	res := api.Build(api.BuildOptions{
		EntryPoints:   []string{main},
		AbsWorkingDir: dir,
		Outfile:       filepath.Join(dir, "bundle.js"),
		Bundle:        true,
		Write:         false,
		Format:        api.FormatESModule,
		Platform:      api.PlatformBrowser,
		Target:        api.ESNext,
		JSX:           api.JSXAutomatic,
		Sourcemap:     api.SourceMapExternal,
		// Stacks need the positions; with it come the names of all of a shared module.
		SourcesContent: api.SourcesContentExclude,
		Metafile:       true,
		Charset:        api.CharsetUTF8,
		LegalComments:  api.LegalCommentsNone,
		LogLevel:       api.LogLevelSilent,
		LogLimit:       50,
		// Not the folder's own tsconfig.json: that one is for the editor.
		TsconfigRaw: `{"compilerOptions":{"jsx":"react-jsx","useDefineForClassFields":true}}`,
		Define:      map[string]string{"process.env.NODE_ENV": `"production"`},
		Loader: map[string]api.Loader{
			".png": data, ".jpg": data, ".jpeg": data, ".gif": data, ".webp": data, ".svg": data, ".woff": data, ".woff2": data, ".mp3": data, ".wav": data,
			".md": api.LoaderText, ".txt": api.LoaderText, ".html": api.LoaderText,
		},
		Plugins: []api.Plugin{sharedModules(exports)},
	})
	out.Errors = append(out.Errors, problems(res.Errors)...)
	out.Warnings = append(out.Warnings, problems(res.Warnings)...)
	if len(out.Errors) > 0 {
		return out
	}
	var js, css, sourceMap []byte
	for _, f := range res.OutputFiles {
		switch {
		case strings.HasSuffix(f.Path, ".js"):
			js = f.Contents
		case strings.HasSuffix(f.Path, ".js.map"):
			sourceMap = f.Contents
		case strings.HasSuffix(f.Path, ".css"):
			css = f.Contents
		}
	}
	style, _ := json.Marshal(string(css))
	out.Code = fmt.Appendf(nil, "%s\nexport const %s = %s;\n//# sourceMappingURL=data:application/json;base64,%s\n",
		js, cssExport, style, base64.StdEncoding.EncodeToString(sourceMap))
	sum := sha256.Sum256(out.Code)
	out.Hash = hex.EncodeToString(sum[:8])
	out.meta = res.Metafile
	return out
}

// inputs are the files it was built from, relative to the plugin's folder, among
// modules that are none.
func (b Bundle) inputs() []string {
	var meta struct {
		Inputs map[string]json.RawMessage `json:"inputs"`
	}
	_ = json.Unmarshal([]byte(b.meta), &meta)
	out := make([]string, 0, len(meta.Inputs))
	for name := range meta.Inputs {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func problems(msgs []api.Message) []Problem {
	out := make([]Problem, 0, len(msgs))
	for _, m := range msgs {
		p := Problem{Text: m.Text}
		for _, n := range m.Notes {
			if n.Text != "" {
				p.Text += "\n" + n.Text
			}
		}
		if l := m.Location; l != nil {
			p.File, p.Line, p.Column, p.LineText = l.File, l.Line, l.Column, l.LineText
		}
		out = append(out, p)
	}
	return out
}

const sharedSpace = "app"

// sharedModules makes imports of the shared packages the window's own modules,
// which it keeps in globalThis.__fleet.
func sharedModules(exports Exports) api.Plugin {
	return api.Plugin{Name: "fleet", Setup: func(b api.PluginBuild) {
		filter := `^(` + strings.ReplaceAll(strings.Join(shared, "|"), ".", `\.`) + `)(/|$)`
		b.OnResolve(api.OnResolveOptions{Filter: filter}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			if a.Namespace == sharedSpace {
				// From the list of names to the module itself.
				return api.OnResolveResult{Path: a.Path, Namespace: sharedSpace + "-module"}, nil
			}
			name := a.Path
			if strings.HasSuffix(name, ".css") {
				// The window has their style sheets already.
				return api.OnResolveResult{Path: name, Namespace: sharedSpace + "-nothing"}, nil
			}
			if strings.HasPrefix(name, "fleet/") {
				for _, ext := range []string{".tsx", ".ts", ".js"} {
					name = strings.TrimSuffix(name, ext)
				}
			}
			if exports == nil {
				return api.OnResolveResult{Path: name, Namespace: sharedSpace + "-module"}, nil
			}
			if _, ok := exports[name]; ok {
				return api.OnResolveResult{Path: name, Namespace: sharedSpace}, nil
			}
			if name == "fleet" || strings.HasPrefix(name, "fleet/") {
				return api.OnResolveResult{Errors: []api.Message{{Text: noModule(name, exports)}}}, nil
			}
			// A part of a package that the window does not share ("yaml/util")
			// comes from the plugin's own node_modules.
			return api.OnResolveResult{}, nil
		})
		// The names of a module, so that a wrong one does not build and unused
		// ones drop out.
		b.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: sharedSpace}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			body := fmt.Sprintf("export { %s } from %q;\n", strings.Join(exports[a.Path], ", "), a.Path)
			return api.OnLoadResult{Contents: &body, Loader: api.LoaderJS}, nil
		})
		b.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: sharedSpace + "-nothing"}, func(api.OnLoadArgs) (api.OnLoadResult, error) {
			body := ""
			return api.OnLoadResult{Contents: &body, Loader: api.LoaderJS}, nil
		})
		b.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: sharedSpace + "-module"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			body := fmt.Sprintf("module.exports = globalThis.__fleet[%q];\n", a.Path)
			return api.OnLoadResult{Contents: &body, Loader: api.LoaderJS}, nil
		})
	}}
}

func noModule(name string, exports Exports) string {
	base := name[strings.LastIndexByte(name, '/')+1:]
	var near []string
	for m := range exports {
		if strings.HasPrefix(m, "fleet/") && strings.Contains(strings.ToLower(m), strings.ToLower(base)) {
			near = append(near, m)
		}
	}
	sort.Strings(near)
	text := fmt.Sprintf("the app has no module %q", name)
	switch {
	case len(near) == 1:
		text += fmt.Sprintf(", did you mean %q?", near[0])
	case len(near) > 1:
		text += ": there are " + strings.Join(near[:min(len(near), 6)], ", ")
	}
	return text
}

// Write puts a bundle where the window loads it from, and drops all but the
// plugin's latest few. A window may still be loading the one before.
func (b Bundle) Write(id string) error {
	dir := filepath.Join(buildDir(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, b.Hash+".js")
	if _, err := os.Stat(path); err != nil {
		tmp, err := os.CreateTemp(dir, ".new-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		_, err = tmp.Write(b.Code)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), path)
		}
		if err != nil {
			return err
		}
	}
	prune(dir, b.Hash)
	return nil
}

func prune(dir, current string) {
	const keep = 4
	old, _ := filepath.Glob(filepath.Join(dir, "*.js"))
	if len(old) <= keep {
		return
	}
	age := func(p string) int64 {
		st, err := os.Stat(p)
		if err != nil {
			return 0
		}
		return st.ModTime().UnixNano()
	}
	sort.Slice(old, func(i, j int) bool { return age(old[i]) < age(old[j]) })
	for _, p := range old[:len(old)-keep] {
		if filepath.Base(p) != current+".js" {
			_ = os.Remove(p)
		}
	}
}
