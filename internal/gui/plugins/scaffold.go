package plugins

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

//go:embed template
var templates embed.FS

// New writes a small working plugin for the user to start from.
func New(id, name string) (Plugin, error) {
	if err := ValidID(id); err != nil {
		return Plugin{}, err
	}
	if name == "" {
		name = strings.ToUpper(id[:1]) + strings.ReplaceAll(id[1:], "-", " ")
	}
	dir := filepath.Join(Dir(), id)
	if _, err := os.Lstat(dir); err == nil {
		return Plugin{}, fmt.Errorf("there is a %s already", dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Plugin{}, err
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return Plugin{}, err
	}
	// Whole or not at all: a running GUI loads what appears.
	tmp, err := os.MkdirTemp(Dir(), ".new-")
	if err != nil {
		return Plugin{}, err
	}
	defer os.RemoveAll(tmp)
	err = fs.WalkDir(templates, "template", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := templates.ReadFile(path)
		if err != nil {
			return err
		}
		t, err := template.New(d.Name()).Delims("[[", "]]").Funcs(template.FuncMap{"json": quoteJSON}).Parse(string(raw))
		if err != nil {
			return err
		}
		var body bytes.Buffer
		if err := t.Execute(&body, map[string]string{"ID": id, "Name": name}); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(tmp, strings.TrimSuffix(d.Name(), ".tmpl")), body.Bytes(), 0o644)
	})
	if err != nil {
		return Plugin{}, err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return Plugin{}, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return Plugin{}, err
	}
	return Read(id), nil
}

func quoteJSON(s string) (string, error) {
	b, err := json.Marshal(s)
	return string(b), err
}
