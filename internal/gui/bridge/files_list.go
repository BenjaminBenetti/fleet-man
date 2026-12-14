package bridge

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Starting devcontainer exec (or ssh) can take much longer than find. Run
// each listing in a subshell so cd and exec leave the workspace intact.
// Input is one escaped path per line, never shell source. The dot preserves
// trailing newlines through command substitution. Listing fields are never
// empty, so two adjacent NULs unambiguously terminate a reply.
const browseScript = `
list_folder() (` + listFilesScript + `)
while IFS= read -r line; do
  dir=$(printf '%b.' "$line")
  if list_folder "${dir%.}" 2>&1; then
    printf '+\0\0'
  else
    printf '!\0\0'
  fi
done
`

var folderEscapes = strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\r", "\\r")

type folderStream struct {
	target fileTarget
	ctx    context.Context
	cancel context.CancelFunc
	stream fleetgrpc.FleetService_ExecClient
	idle   *time.Timer
}

// Reuse only the connection. Every visit, including Back and Refresh, reads
// the current directory contents. Overlapping calls get independent streams
// so a slow lookup cannot block another request or consume its reply.
func (s *Session) listFolder(ctx context.Context, f fileBrowser, dir string) (directory, error) {
	s.mu.Lock()
	r := s.folders
	s.folders = nil
	s.mu.Unlock()
	if r != nil && (!r.idle.Stop() || r.target != f.fileTarget || r.ctx.Err() != nil) {
		r.cancel()
		r = nil
	}
	for {
		fresh := r == nil
		if fresh {
			life, cancel := context.WithCancel(s.ctx)
			r = &folderStream{target: f.fileTarget, ctx: life, cancel: cancel}
		}
		stop := context.AfterFunc(ctx, r.cancel)
		raw, err := r.read(f.svc, dir)
		stop()
		if err == nil && ctx.Err() == nil {
			s.keepFolders(r)
			return folderReply(raw)
		}
		r.cancel()
		if ctx.Err() != nil {
			return directory{}, ctx.Err()
		}
		if errors.Is(err, errListingTooLarge) {
			return directory{}, err
		}
		if fresh {
			// Backends without interactive stdin can still list via argv.
			return f.list(ctx, dir)
		}
		// The remote end went away while idle. Reconnect once.
		r = nil
	}
}

func (s *Session) keepFolders(r *folderStream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.folders == nil {
		r.idle = time.AfterFunc(time.Minute, r.cancel)
		s.folders = r
	} else {
		r.cancel()
	}
}

func folderReply(raw []byte) (directory, error) {
	body := raw[:len(raw)-3]
	if raw[len(body)] == '!' {
		// cd prints its diagnostic after the NUL-terminated workspace.
		msg := strings.TrimSpace(string(body[bytes.LastIndexByte(body, 0)+1:]))
		if msg == "" {
			msg = "cannot read folder"
		}
		return directory{}, errors.New(msg)
	}
	return parseDirectory(string(body))
}

var errListingTooLarge = errors.New("too much data to display")

func (r *folderStream) read(svc fleetgrpc.FleetServiceClient, dir string) ([]byte, error) {
	if r.stream == nil {
		stream, err := svc.Exec(r.ctx)
		if err != nil {
			return nil, err
		}
		r.stream = stream
		start := &fleetgrpc.ExecStart{
			Fleet: r.target.Fleet, Instance: r.target.Instance, Quiet: true,
			Argv: []string{"sh", "-c", browseScript},
		}
		if err := stream.Send(&fleetgrpc.ExecIn{Msg: &fleetgrpc.ExecIn_Start{Start: start}}); err != nil {
			return nil, err
		}
	}
	line := []byte(folderEscapes.Replace(dir) + "\n")
	if err := r.stream.Send(&fleetgrpc.ExecIn{Msg: &fleetgrpc.ExecIn_Stdin{Stdin: line}}); err != nil {
		return nil, err
	}
	var raw []byte
	for {
		out, err := r.stream.Recv()
		if err != nil {
			return nil, err
		}
		if out.GetExit() != nil {
			return nil, errors.New("folder reader exited")
		}
		if len(raw)+len(out.GetStdout()) > maxExecOutput+3 {
			return nil, errListingTooLarge
		}
		raw = append(raw, out.GetStdout()...)
		if bytes.HasSuffix(raw, []byte("+\x00\x00")) || bytes.HasSuffix(raw, []byte("!\x00\x00")) {
			return raw, nil
		}
	}
}
