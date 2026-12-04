// Package projectsettings implements Fleet's private checkout settings protocol.
// The helper runs as the remote user. Only the daemon owns a canonical document.
package projectsettings

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
)

const (
	MaxDocument = 256 << 10
	MaxMessage  = 2 * MaxDocument
	LegacyFile  = "/fleet-mounts/files/claude-settings.local.json"
	leaf        = ".claude/settings.local.json"
)

var (
	ErrScope    = errors.New("cannot establish project identity; check the workspace, Git history and MCP declaration")
	ErrPath     = errors.New("checkout settings path is tracked, foreign, or inaccessible")
	ErrAtomic   = errors.New("workspace filesystem does not support atomic settings exchange")
	ErrIgnore   = errors.New("checkout settings must be excluded by Git and writable by the remote user")
	ErrJSON     = errors.New("settings must be a complete JSON object of at most 256 KiB")
	ErrChanged  = errors.New("checkout changed during synchronization")
	ErrLocation = errors.New("review the previous launch-directory settings and receipt before synchronizing the Git-root file")
	ErrLegacy   = errors.New("the fleet's shared settings mount is missing or its file is unreadable")
)

func Hash(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func ValidHash(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && s == hex.EncodeToString(b)
}

func ValidDocument(data []byte) bool {
	b := bytes.TrimSpace(data)
	return len(data) <= MaxDocument && len(b) > 0 && b[0] == '{' && json.Valid(data)
}

func emptyObject(data []byte) bool {
	var compact bytes.Buffer
	return json.Compact(&compact, data) == nil && compact.String() == "{}"
}

func ReadBounded(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("size limit exceeded")
	}
	return b, err
}

// LimitOutput bounds a subprocess stdout stream without collecting its stderr.
func LimitOutput(w io.Writer, max int) io.Writer { return &limitedOutput{w: w, left: max} }

type limitedOutput struct {
	w    io.Writer
	left int
}

func (w *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > w.left {
		return 0, errors.New("size limit exceeded")
	}
	w.left -= len(p)
	return w.w.Write(p)
}

// Common records exactly which canonical revision was last installed. Revision
// zero is the initial seed, distinct from a later, deliberate reset to {}.
type Common struct {
	Scope    string
	Revision uint64
	Digest   string
}

type Snapshot struct {
	Refresh bool // Git HEAD changed since the checkout receipt was saved.
	Scope   string
	Common  Common
	Kind    string // missing, regular or legacy
	Data    []byte
	// Legacy is the fleet's old shared file, which instances from before
	// project sync link to, when it has content: on first contact only.
	Legacy []byte `json:",omitempty"`
}

type Request struct {
	Project  string // hash of daemon-owned fleet identity
	Expect   string // empty for inspect, otherwise the prior Snapshot fingerprint
	Revision uint64
	Data     []byte
}

type Reply struct {
	Snapshot *Snapshot
	Problem  string
}

func (s Snapshot) Fingerprint() string {
	b, _ := json.Marshal(s)
	return Hash(b)
}

// Revision is the daemon's persisted state. Data is kept byte-for-byte.
type Revision struct {
	Number uint64
	Data   []byte
}

// Merge merges two copies of the settings, each changed from base (nil when
// it is not known), into one: the daemon's is current, the checkout's
// incoming.
type Merge func(base, current, incoming []byte) ([]byte, error)

// Next is the revision after a checkout's snapshot meets the daemon's head.
// Nothing is held for review: a change made on the current revision is taken
// as it is, and changes made at once on both sides merge, from base, the
// revision the checkout last installed when the daemon still has it.
//
// A checkout's first contact adds what it has: the first checkout of a
// project seeds it, with the fleet's old shared file when that has content,
// and a later one merges its own file in. A fresh checkout with no file of
// its own takes the head. Removing the file resets the settings to {}, unless
// they changed meanwhile.
func Next(s Snapshot, head Revision, base []byte, merge Merge) (Revision, error) {
	if !ValidHash(s.Scope) || (s.Kind != "missing" && s.Kind != "regular" && s.Kind != "legacy") || !ValidDocument(s.Data) || (s.Legacy != nil && !ValidDocument(s.Legacy)) {
		return head, ErrJSON
	}
	if s.Common.Scope != "" && s.Common.Scope != s.Scope {
		return head, ErrScope
	}
	ahead := func(data []byte) Revision {
		return Revision{Number: max(head.Number, s.Common.Revision) + 1, Data: data}
	}
	combine := func(base, data []byte) (Revision, error) {
		if bytes.Equal(data, head.Data) {
			return head, nil
		}
		merged, err := merge(base, head.Data, data)
		if err != nil || !ValidDocument(merged) {
			return head, ErrJSON
		}
		if bytes.Equal(merged, head.Data) {
			return head, nil
		}
		return ahead(merged), nil
	}
	if s.Common.Scope == "" {
		data := s.Data
		if s.Kind == "missing" {
			if head.Number != 0 || s.Legacy == nil {
				return head, nil
			}
			data = s.Legacy
		}
		if head.Number == 0 {
			if s.Kind == "regular" && s.Legacy != nil && !bytes.Equal(s.Legacy, data) {
				merged, err := merge(nil, s.Legacy, data)
				if err != nil || !ValidDocument(merged) {
					return head, ErrJSON
				}
				data = merged
			}
			if bytes.Equal(data, head.Data) || emptyObject(data) && emptyObject(head.Data) {
				return head, nil
			}
			return Revision{Number: 1, Data: data}, nil
		}
		if emptyObject(data) {
			return head, nil
		}
		return combine(nil, data)
	}
	if s.Kind == "missing" {
		if s.Common.Revision != head.Number || s.Common.Digest != Hash(head.Data) || emptyObject(head.Data) {
			return head, nil
		}
		return ahead([]byte("{}")), nil
	}
	switch {
	case s.Common.Revision > head.Number:
		// The daemon lost revisions the checkout saw: keep what it has.
		return combine(nil, s.Data)
	case Hash(s.Data) == s.Common.Digest:
		return head, nil
	case s.Common.Revision == head.Number && s.Common.Digest == Hash(head.Data):
		return ahead(s.Data), nil
	}
	return combine(base, s.Data)
}
