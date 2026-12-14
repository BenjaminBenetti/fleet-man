package bridge

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/gorilla/websocket"
)

// Run the actual scripts through Exec, with a temporary directory as the
// instance's workspace. No devcontainer or real daemon is needed.
func browserClient(t *testing.T) (*client, string, fileTarget) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the scripts target Linux instances")
	}
	root := t.TempDir()
	d := startDaemon(t)
	id := "id"
	d.state.Fleets["alpha"].Instances = []*fleetgrpc.Instance{{Name: "one", ContainerId: &id}}
	d.exec = func(argv []string) (string, int) {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			return string(out), 1
		}
		return string(out), 0
	}
	b, url := startBridge(t)
	c := dial(t, b, url)
	c.push("stateChanged", nil)
	return c, root, fileTarget{instanceRef: instanceRef{Fleet: "alpha", Instance: "one"}, Gen: b.link.generation(), ContainerID: "id"}
}

func TestFileBrowserWorkspace(t *testing.T) {
	c, root, target := browserClient(t)
	name := "-'a\n ☃ $(touch NO) &.txt"
	if err := os.WriteFile(filepath.Join(root, name), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	type params struct {
		fileTarget
		Dir, Name string
	}
	if _, err := c.call("files.mkdir", params{target, root, ".notes"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"..", "../elsewhere", "a/b", ".", "", "null\x00byte"} {
		if _, err := c.call("files.mkdir", params{target, root, bad}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for from, to := range map[string]string{"link": ".notes", "broken": "nothing"} {
		if err := os.Symlink(to, filepath.Join(root, from)); err != nil {
			t.Fatal(err)
		}
	}
	list := func(path string) directory {
		t.Helper()
		raw, werr := c.call("files.list", params{target, path, ""})
		if werr != nil {
			t.Fatal(werr)
		}
		var got directory
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	dir := list("")
	if dir.Workspace != root || dir.Dir != root || len(dir.Entries) != 4 {
		t.Fatalf("workspace listing: %+v", dir)
	}
	files := make(map[string]fileEntry)
	for _, e := range dir.Entries {
		files[e.Name] = e
	}
	if f := files[name]; f.Kind != "file" || f.Size != 5 || f.Time == 0 || f.Link {
		t.Errorf("file metadata: %+v", f)
	}
	if files[".notes"].Kind != "folder" || !files["link"].Link || files["link"].Kind != "folder" ||
		!files["broken"].Link || files["broken"].Kind != "other" {
		t.Errorf("folder and link metadata: %+v", files)
	}
	dir = list(filepath.Join(root, "link"))
	if dir.Workspace != root || dir.Dir != filepath.Join(root, ".notes") || dir.Entries == nil || len(dir.Entries) != 0 {
		t.Errorf("followed directory: %+v", dir)
	}
	if _, err := c.call("files.list", params{target, "relative", ""}); err == nil {
		t.Error("accepted a relative path")
	}
	stale := target
	stale.Gen++
	if _, err := c.call("files.list", stale); err == nil {
		t.Error("accepted a selection from another daemon")
	}
	target.ContainerID = "previous"
	if _, err := c.call("files.mkdir", params{target, root, "stale"}); err == nil {
		t.Error("accepted a folder creation on a replaced instance")
	}
}

func TestFileBrowserRead(t *testing.T) {
	c, root, target := browserClient(t)
	name := filepath.Join(root, "'$file name\n")
	payload := []byte{0, '\n', 0xff, '\r', 7, 4, 5, 6}
	if err := os.WriteFile(name, payload, 0600); err != nil {
		t.Fatal(err)
	}
	type params struct {
		fileTarget
		Paths []string
		Limit int
	}
	for _, bad := range []params{
		{target, []string{name}, 0}, {target, []string{name, name}, maxFilePreview},
		{target, []string{"relative"}, 5}, {target, nil, 10},
	} {
		if _, err := c.call("files.read", bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	id := c.start("files.read", params{target, []string{name, root, name + ".missing", name}, 5})
	for _, want := range [][]byte{payload[:5], nil, nil, payload[:5]} {
		for {
			kind, data, err := c.ws.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			if kind != websocket.BinaryMessage {
				var frame serverFrame
				if json.Unmarshal(data, &frame) == nil && frame.Push != "" {
					continue
				}
				t.Fatalf("expected bytes, got %s", data)
			}
			if len(data) < 4 || binary.BigEndian.Uint32(data) != id || !bytes.Equal(data[4:], want) {
				t.Fatalf("frame %v, want id %d and %v", data, id, want)
			}
			break
		}
	}
	if f := c.reply(id); !f.End || f.Error != nil {
		t.Fatalf("end: %+v", f)
	}
}

func TestFileBrowserCopy(t *testing.T) {
	c, root, target := browserClient(t)
	payload := []byte("sample")
	src := filepath.Join(root, "-$(touch NO).txt")
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatal(err)
	}
	type params struct {
		fileTarget
		Op, Dir string
		Paths   []string
	}
	id := c.start("files.copy", params{target, "copy", root, []string{src, src}})
	for _, suffix := range []string{" copy", " copy 2"} {
		f := c.reply(id)
		var dst string
		want := filepath.Join(root, "-$(touch NO)"+suffix+".txt")
		if err := json.Unmarshal(f.Event, &dst); err != nil || dst != want {
			t.Fatalf("got %q %v, want %q", f.Event, f.Error, want)
		}
		if got, err := os.ReadFile(want); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("%q: %q %v", want, got, err)
		}
	}
	if f := c.reply(id); !f.End || f.Error != nil {
		t.Fatalf("end: %+v", f)
	}
	if _, err := os.Stat(filepath.Join(root, "NO")); !os.IsNotExist(err) {
		t.Fatal("a filename was interpreted as a command")
	}
	for _, bad := range []params{
		{target, "copy", root, []string{root}}, {target, "unknown", root, []string{src}},
		{target, "upload", root, []string{"relative"}}, {target, "download", ".", []string{src}},
	} {
		if _, err := c.call("files.copy", bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestBrowserDownloadName(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink("missing", filepath.Join(dir, ".env")); err != nil {
		t.Fatal(err)
	}
	got, err := (browserPolicy{".env"}).ResolveDest(dir, "../../other")
	if err != nil || got != filepath.Join(dir, ".env copy") {
		t.Fatalf("got %q %v", got, err)
	}
	for _, name := range []string{"..", "/", "../bad", "a/b", ""} {
		if _, err := (browserPolicy{name}).ResolveDest(dir, "ok"); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestParseDirectory(t *testing.T) {
	wire := func(fields ...string) string { return strings.Join(fields, "\x00") + "\x00" }
	for _, bad := range []string{
		"", wire("relative", "/"), wire("/home", "/home", "filename"), wire("/", "/", "../bad", "ff", "0", "0"),
		wire("/", "/", "hello", "", "0", "0"), wire("/", "/", "hello", "ff", "no", "1"),
	} {
		if _, err := parseDirectory(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	dir, err := parseDirectory(wire("/", "/", "file\xff", "ff", "3", "1", "file", "ff", "5", "7.001"))
	if err != nil || dir.Skipped != 1 || len(dir.Entries) != 1 || dir.Entries[0].Time != 7 {
		t.Errorf("got %+v %v", dir, err)
	}
}

func TestDocumentSample(t *testing.T) {
	makeArchive := func(name, data string) []byte {
		t.Helper()
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	doc := makeArchive("word/document.xml", "<w:p><w:t>Salt &amp; pepper</w:t></w:p>")
	if got := string(documentSample(doc, "notes.docx")); got != "Salt & pepper" {
		t.Errorf("sample: %q", got)
	}
	if got := string(documentSample(doc, "archive.ZIP")); got != "word/document.xml\n" {
		t.Errorf("listing: %q", got)
	}
	if got := string(documentSample(makeArchive("Thumbnails/thumbnail.png", "picture"), "test.odt")); got != "picture" {
		t.Errorf("thumbnail: %q", got)
	}
	if got := documentSample(makeArchive("docProps/thumbnail.jpeg", strings.Repeat("a", 2<<20+1)), "huge.pptx"); len(got) != 0 {
		t.Error("used oversized embedded picture")
	}
	if documentSample([]byte("not an archive"), "test.docx") != nil {
		t.Error("accepted malformed archive")
	}
}
