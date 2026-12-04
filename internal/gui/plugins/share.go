package plugins

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
)

// Plugins are shared as a zip file with a folder for each, named by its id. Any
// other zip that has plugins somewhere in it can be imported as well, such as
// GitHub's of a repository.

const (
	// maxShared bounds what an archive unpacks to, maxSharedFiles the files in it.
	maxShared      = 64 << 20
	maxSharedFiles = 20000
	// maxManifest bounds a plugin.json of an archive.
	maxManifest = 1 << 20
)

// Shared is a plugin of an archive.
type Shared struct {
	// Its ID is the one it would get.
	Plugin
	// Folder is where it is in the archive, "." at the top.
	Folder string `json:"folder"`
	Files  int    `json:"files"`
	Size   int64  `json:"size"`
}

// Pick is a plugin of an archive to import, and the id it gets.
type Pick struct {
	Folder string `json:"folder"`
	ID     string `json:"id"`
}

// unshared is what is left out of archives, on both ends: what is hidden may be
// private (.env, .git), and is not a part of a plugin.
func unshared(name string) bool { return strings.HasPrefix(name, ".") || name == "__MACOSX" }

// ---- export --------------------------------------------------------------------------

// Export writes plugins to a zip file. What they keep (Store) is not in it.
func Export(ids []string, to string) error {
	if len(ids) == 0 {
		return errors.New("no plugins to export")
	}
	exports, err := LoadExports()
	if err != nil {
		return err
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	var size int64
	files := 0
	for _, id := range ids {
		p, err := Find(id)
		if err != nil {
			return err
		}
		found, err := sharedFiles(p, exports)
		if err != nil {
			return fmt.Errorf("plugin %s: %w", id, err)
		}
		names := make([]string, 0, len(found))
		for name := range found {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			n, err := addFile(z, id+"/"+name, found[name])
			if err != nil {
				return fmt.Errorf("plugin %s: %w", id, err)
			}
			size += n
			files++
			if size > maxShared || files > maxSharedFiles {
				return tooMuch()
			}
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	return atomicfile.Write(to, out.Bytes(), 0o644)
}

func tooMuch() error {
	return fmt.Errorf("that is too much to share: %d MB and %d files at most", maxShared>>20, maxSharedFiles)
}

func addFile(z *zip.Writer, name, from string) (int64, error) {
	f, err := os.Open(from)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: st.ModTime()}
	h.SetMode(sharedMode(st.Mode()))
	w, err := z.CreateHeader(h)
	if err != nil {
		return 0, err
	}
	return io.Copy(w, io.LimitReader(f, maxShared+1))
}

func sharedMode(m fs.FileMode) fs.FileMode {
	if m&0o111 != 0 {
		return 0o755
	}
	return 0o644
}

// sharedFiles are those of a plugin that make it work elsewhere, by their path
// in its folder: all but the hidden ones, and of node_modules the packages that
// it is built from.
func sharedFiles(p Plugin, exports Exports) (map[string]string, error) {
	root, err := filepath.EvalSymlinks(p.Dir)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	add := func(dir string) error {
		return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path != dir && (unshared(d.Name()) || d.Name() == "node_modules") {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			st, err := os.Stat(path)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				// A link to nothing.
				return nil
			case err != nil:
				return err
			case st.IsDir():
				return fmt.Errorf("%s is a link to a folder, which cannot be exported", rel)
			case !st.Mode().IsRegular():
				return nil
			}
			if len(out) >= maxSharedFiles {
				return tooMuch()
			}
			out[filepath.ToSlash(rel)] = path
			return nil
		})
	}
	if err := add(root); err != nil {
		return nil, err
	}
	packages := map[string]bool{}
	for _, in := range Build(p, exports).inputs() {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(in))); err != nil {
			// Not a file, but a module of the window's, for example.
			continue
		}
		if pkg := packageOf(in); pkg != "" && !hidden(in) {
			if !packages[pkg] {
				packages[pkg] = true
				if err := add(filepath.Join(root, filepath.FromSlash(pkg))); err != nil {
					return nil, err
				}
			}
			continue
		}
		if out[in] == "" {
			return nil, fmt.Errorf("it is built from %s: only what is in its folder, and not hidden there, can be exported", in)
		}
	}
	return out, nil
}

// packageOf is the folder of the package that a file is of, "" of none.
func packageOf(file string) string {
	parts := strings.Split(file, "/")
	for i := len(parts) - 2; i >= 0; i-- {
		if parts[i] != "node_modules" {
			continue
		}
		n := i + 2
		if strings.HasPrefix(parts[i+1], "@") {
			n++
		}
		if n < len(parts) {
			return strings.Join(parts[:n], "/")
		}
	}
	return ""
}

// hidden reports whether a file, or a folder it is in, is left out of archives.
func hidden(file string) bool { return slices.ContainsFunc(strings.Split(file, "/"), unshared) }

// ---- import --------------------------------------------------------------------------

type archive struct {
	*zip.ReadCloser
	name string
	// plugins are the files of each, by its folder.
	plugins map[string][]*zip.File
}

func openArchive(file string) (*archive, error) {
	z, err := zip.OpenReader(file)
	if errors.Is(err, zip.ErrFormat) {
		return nil, fmt.Errorf("%s is not a zip file", file)
	}
	if err != nil {
		return nil, err
	}
	a := &archive{ReadCloser: z, name: filepath.Base(file), plugins: map[string][]*zip.File{}}
	if err := a.sort(); err != nil {
		_ = z.Close()
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return a, nil
}

func (a *archive) sort() error {
	var files []*zip.File
	var size uint64
	for _, f := range a.File {
		// Some on Windows write it their way.
		name := strings.ReplaceAll(f.Name, `\`, "/")
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return fmt.Errorf("it has a file outside of it, %q", f.Name)
		}
		f.Name = path.Clean(name)
		// Neither folders nor links.
		if !f.Mode().IsRegular() || hidden(f.Name) {
			continue
		}
		files = append(files, f)
		if size += f.UncompressedSize64; size > maxShared || len(files) > maxSharedFiles {
			return tooMuch()
		}
	}
	for _, f := range files {
		if path.Base(f.Name) == ManifestName && packageOf(f.Name) == "" {
			a.plugins[path.Dir(f.Name)] = nil
		}
	}
	// A plugin.json within a plugin is a file of it.
	folderOf := func(name string) string {
		found := ""
		for dir := path.Dir(name); ; dir = path.Dir(dir) {
			if _, ok := a.plugins[dir]; ok {
				found = dir
			}
			if dir == "." {
				return found
			}
		}
	}
	for _, f := range files {
		if dir := folderOf(f.Name); dir != "" {
			a.plugins[dir] = append(a.plugins[dir], f)
		}
	}
	for dir, list := range a.plugins {
		if len(list) == 0 {
			delete(a.plugins, dir)
		}
	}
	if len(a.plugins) == 0 {
		return fmt.Errorf("it has no plugin: no folder of it has a %s", ManifestName)
	}
	return nil
}

var notID = regexp.MustCompile(`[^a-z0-9]+`)

// read reads the manifest of the plugin in folder.
func (a *archive) read(folder string) (Shared, error) {
	s := Shared{Folder: folder, Files: len(a.plugins[folder])}
	name := path.Base(folder)
	if folder == "." {
		name, _, _ = strings.Cut(a.name, ".")
	}
	id := strings.Trim(notID.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if id = strings.Trim(id[:min(len(id), 48)], "-"); id == "" {
		id = "plugin"
	}
	for _, f := range a.plugins[folder] {
		s.Size += int64(f.UncompressedSize64)
		if f.Name != path.Join(folder, ManifestName) {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return s, err
		}
		raw, err := io.ReadAll(io.LimitReader(r, maxManifest))
		_ = r.Close()
		if err != nil {
			return s, err
		}
		s.Plugin = parse(id, raw, nil)
	}
	return s, nil
}

// Inspect lists the plugins of an archive.
func Inspect(file string) ([]Shared, error) {
	a, err := openArchive(file)
	if err != nil {
		return nil, err
	}
	defer a.Close()
	var out []Shared
	for folder := range a.plugins {
		s, err := a.read(folder)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Folder < out[j].Folder })
	return out, nil
}

// Import takes plugins from an archive. One that is there already moves to the
// trash; what it keeps (Store) stays.
func (m *Manager) Import(file string, picks []Pick) error {
	a, err := openArchive(file)
	if err != nil {
		return err
	}
	defer a.Close()
	seen := map[string]bool{}
	for _, p := range picks {
		if err := ValidID(p.ID); err != nil {
			return err
		}
		if seen[p.ID] {
			return fmt.Errorf("two plugins cannot both be %q", p.ID)
		}
		seen[p.ID] = true
		if a.plugins[p.Folder] == nil {
			return fmt.Errorf("%s has no plugin %q", file, p.Folder)
		}
		s, err := a.read(p.Folder)
		if err != nil {
			return err
		}
		if len(s.Errors) > 0 {
			return fmt.Errorf("%s: %s", s.Name, s.Errors[0])
		}
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return err
	}
	// Whole or not at all: a running GUI loads what appears.
	tmp, err := os.MkdirTemp(Dir(), ".import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, p := range picks {
		if err := a.unpack(p.Folder, filepath.Join(tmp, p.ID)); err != nil {
			return err
		}
	}
	if err := m.place(tmp, picks); err != nil {
		return err
	}
	m.Look()
	return nil
}

func (a *archive) unpack(folder, to string) error {
	left := int64(maxShared)
	for _, f := range a.plugins[folder] {
		rel := f.Name
		if folder != "." {
			rel = strings.TrimPrefix(f.Name, folder+"/")
		}
		n, err := unpackFile(f, filepath.Join(to, filepath.FromSlash(rel)), left)
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		// Not what the archive says they are.
		if left -= n; left < 0 {
			return tooMuch()
		}
	}
	return nil
}

func unpackFile(f *zip.File, to string, limit int64) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return 0, err
	}
	r, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer r.Close()
	w, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, sharedMode(f.Mode()))
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(w, io.LimitReader(r, limit+1))
	return n, errors.Join(err, w.Close())
}

// place moves unpacked plugins to where they belong, unseen by a look.
func (m *Manager) place(from string, picks []Pick) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range picks {
		dir := filepath.Join(Dir(), p.ID)
		old := ""
		if _, err := os.Lstat(dir); err == nil {
			if old, err = toTrash(p.ID); err != nil {
				return err
			}
		}
		if err := os.Rename(filepath.Join(from, p.ID), dir); err != nil {
			if old != "" {
				_ = os.Rename(old, dir)
			}
			return err
		}
		// Of a zip file, it is the user's own now.
		forget(p.ID)
	}
	return nil
}
