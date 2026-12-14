package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/execstream"
)

// An open browser follows the selection. A request, including one delayed by
// a desktop file picker, belongs to just one daemon and instance.
type fileTarget struct {
	instanceRef
	Gen         int    `json:"gen"`
	ContainerID string `json:"containerId"`
}

type fileBrowser struct {
	fileTarget
	svc fleetgrpc.FleetServiceClient
}

func (b *Bridge) files(ctx context.Context, target fileTarget) (fileBrowser, error) {
	if target.Fleet == "" || target.Instance == "" {
		return fileBrowser{}, errors.New("select an instance")
	}
	svc, err := b.link.service(ctx)
	if err != nil {
		return fileBrowser{}, err
	}
	// The connection is pinned now. A later switch closes it.
	if b.link.generation() != target.Gen {
		return fileBrowser{}, errors.New("switched to another fleet")
	}
	if target.ContainerID != "" {
		var id string
		for _, i := range fleetNamed(b.link.lastState(), target.Fleet).GetInstances() {
			if i.GetName() == target.Instance {
				id = i.GetContainerId()
				break
			}
		}
		if id != target.ContainerID {
			return fileBrowser{}, errors.New("the instance has changed, refresh the browser")
		}
	}
	return fileBrowser{target, svc}, nil
}

func (b *Bridge) registerFiles() {
	b.on("files.list", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			fileTarget
			Dir string
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(c.ctx, instanceCommandTimeout)
		defer cancel()
		f, err := b.files(ctx, p.fileTarget)
		if err != nil {
			return nil, err
		}
		if p.Dir == "" {
			p.Dir = "."
		} else if !path.IsAbs(p.Dir) || strings.ContainsRune(p.Dir, 0) {
			return nil, errors.New("expected an absolute folder path")
		}
		return c.Session.listFolder(ctx, f, p.Dir)
	})
	b.on("files.mkdir", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			fileTarget
			Dir, Name string
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		if !path.IsAbs(p.Dir) || !fileName(p.Name) {
			return nil, errors.New("invalid folder name")
		}
		ctx, cancel := context.WithTimeout(c.ctx, instanceCommandTimeout)
		defer cancel()
		f, err := b.files(ctx, p.fileTarget)
		if err != nil {
			return nil, err
		}
		_, err = f.run(ctx, 0, "mkdir", path.Join(p.Dir, p.Name))
		return nil, err
	})
	b.onStream("files.read", b.readFiles)
	b.onStream("files.copy", b.copyFiles)
}

// All names are argv entries, including ones that look like shell syntax.
// Commands here run as the workspace user, quietly, even on a remote daemon.
func (f fileBrowser) run(ctx context.Context, limit int, argv ...string) ([]byte, error) {
	out, stderr := cappedBuffer{limit: limit}, cappedBuffer{limit: 4096}
	code, err := execstream.Run(ctx, f.svc, execstream.Options{
		Fleet: f.Fleet, Instance: f.Instance, Argv: argv, Quiet: true,
		Stdout: &out, Stderr: &stderr,
	})
	if err != nil || code != 0 {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, errors.New(msg)
		}
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%s exited with status %d", argv[0], code)
	}
	if out.over {
		return nil, errors.New("too much data to display")
	}
	return out.Bytes(), nil
}

type directory struct {
	Workspace string      `json:"workspace"`
	Dir       string      `json:"dir"`
	Entries   []fileEntry `json:"entries"`
	Skipped   int         `json:"skipped,omitempty"`
}

type fileEntry struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Link bool   `json:"link,omitempty"`
	Size int64  `json:"size"`
	Time int64  `json:"time"`
}

// The exec working directory is the workspace *inside* the instance. The
// recorded WorkspaceDir can be a completely different path on the daemon.
// NULs separate fields so even a newline is part of the name. GNU find does
// the whole listing in one pass. BusyBox lacks -printf.
const listFilesScript = `
export LC_ALL=C
unset CDPATH
printf '%s\0' "$PWD"
cd -P "$1" || exit 1
printf '%s\0' "$PWD"
if find . -maxdepth 0 -printf '' 2>/dev/null; then
  exec find . -mindepth 1 -maxdepth 1 -printf '%f\0%y%Y\0%s\0%T@\0'
fi
[ -r . ] || { echo "Cannot read $PWD" >&2; exit 1; }
for f in ./* ./.[!.]* ./..?*; do
  if [ -d "$f" ]; then k=d
  elif [ -f "$f" ]; then k=f
  elif [ -L "$f" ] || [ -e "$f" ]; then k=?
  else continue; fi
  t=$k
  if [ -L "$f" ]; then t=l; fi
  info=$(stat -c '%s %Y' "$f") || continue
  printf '%s\0%s%s\0%s\0%s\0' "${f#./}" "$t" "$k" "${info% *}" "${info#* }"
done
`

func (f fileBrowser) list(ctx context.Context, dir string) (directory, error) {
	raw, err := f.run(ctx, maxExecOutput, "sh", "-c", listFilesScript, "files", dir)
	if err != nil {
		return directory{}, err
	}
	return parseDirectory(string(raw))
}

func fileName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00") && utf8.ValidString(name)
}

func parseDirectory(raw string) (directory, error) {
	invalid := errors.New("invalid folder listing from the instance")
	parts := strings.Split(raw, "\x00")
	if len(parts) < 3 || (len(parts)-3)%4 != 0 || parts[len(parts)-1] != "" ||
		!path.IsAbs(parts[0]) || !path.IsAbs(parts[1]) || !utf8.ValidString(parts[0]) || !utf8.ValidString(parts[1]) {
		return directory{}, invalid
	}
	dir := directory{Workspace: parts[0], Dir: parts[1], Entries: make([]fileEntry, 0, len(parts)/4)}
	for i := 2; i < len(parts)-1; i += 4 {
		name, types := parts[i], parts[i+1]
		// JSON cannot round-trip arbitrary byte strings. Never turn two
		// different names into the same replacement character.
		if !utf8.ValidString(name) {
			dir.Skipped++
			continue
		}
		size, err := strconv.ParseInt(parts[i+2], 10, 64)
		secs, _, _ := strings.Cut(parts[i+3], ".")
		mtime, timeErr := strconv.ParseInt(secs, 10, 64)
		if !fileName(name) || len(types) != 2 || err != nil || timeErr != nil {
			return directory{}, invalid
		}
		e := fileEntry{Name: name, Kind: "other", Link: types[0] == 'l', Size: size, Time: mtime}
		switch types[1] {
		case 'd':
			e.Kind = "folder"
		case 'f':
			e.Kind = "file"
		}
		dir.Entries = append(dir.Entries, e)
	}
	return dir, nil
}

// One exec can read a screenful of short text samples. Bound both the
// instance read and the response, and keep bytes intact over PTY backends.
// Never open a device, pipe or socket for a preview.
// When available, ffmpeg can reduce large media to a single frame before
// transfer. Give it only the open file, never a URL or access to other
// resources referenced by a playlist. Older versions use a non-seekable pipe.
const readFilesScript = `
limit=$1
poster=$2
shift 2
frame() {
  command -v ffmpeg >/dev/null 2>&1 || return 1
  proto=pipe
  if ffmpeg -v error -protocols | grep -q '^  fd$'; then proto=fd; fi
  ffmpeg -v error -nostdin -threads 1 -protocol_whitelist "$proto" -i "$proto:" \
    -vf 'scale=w=min(320\,iw):h=min(320\,ih):force_original_aspect_ratio=decrease' \
    -frames:v 1 -threads 1 -c:v png -f image2pipe pipe:1 < "$1"
}
for f do
  if [ -f "$f" ] && [ -r "$f" ]; then
    if [ "$poster" = true ]; then
      (frame "$f" 2>/dev/null || head -c "$limit" < "$f") | head -c "$limit" | base64
    else
      head -c "$limit" < "$f" | base64
    fi
  fi
  printf '\0'
done
`

const maxFilePreview = 16 << 20

func (b *Bridge) readFiles(c *Call, raw json.RawMessage) error {
	var p struct {
		fileTarget
		Paths    []string
		Limit    int
		Document bool
		Poster   bool
	}
	if err := bind(raw, &p); err != nil {
		return err
	}
	if len(p.Paths) < 1 || len(p.Paths) > 32 || p.Limit <= 0 || p.Limit > maxFilePreview/len(p.Paths) {
		return errors.New("invalid preview size")
	}
	for _, name := range p.Paths {
		if !path.IsAbs(name) {
			return errors.New("expected an absolute file path")
		}
	}
	ctx, cancel := context.WithTimeout(c.ctx, instanceCommandTimeout)
	defer cancel()
	f, err := b.files(ctx, p.fileTarget)
	if err != nil {
		return err
	}
	argv := append([]string{"sh", "-c", readFilesScript, "files", strconv.Itoa(p.Limit), strconv.FormatBool(p.Poster)}, p.Paths...)
	encoded, err := f.run(ctx, (p.Limit*2+8)*len(p.Paths), argv...)
	if err != nil {
		return err
	}
	for _, name := range p.Paths {
		buf, rest, ok := bytes.Cut(encoded, []byte{0})
		if !ok {
			return errors.New("incomplete file preview")
		}
		encoded = rest
		n, err := base64.StdEncoding.Decode(buf, buf)
		if err != nil || n > p.Limit {
			return errors.New("invalid file preview")
		}
		sample := buf[:n]
		if p.Document {
			sample = documentSample(sample, name)
		}
		if _, err := c.Write(sample); err != nil {
			return err
		}
	}
	return nil
}
