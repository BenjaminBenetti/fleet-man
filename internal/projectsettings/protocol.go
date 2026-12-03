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
	ErrLegacy   = errors.New("review the existing local and legacy settings before synchronizing")
	ErrConflict = errors.New("local and shared settings have diverged; review both copies")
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
	Refresh      bool // Git HEAD changed since the checkout receipt was saved.
	Scope        string
	Common       Common
	Kind         string // missing, regular or legacy
	Data         []byte
	LegacyDigest string // populated legacy backing, on first contact only
	Reviewed     bool   // operator selected this exact document for this project
}

type Request struct {
	Detach   bool   // preserve a populated legacy link locally without endorsing its scope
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

// Next compares both sides to the last acknowledged revision. Independent
// concurrent edits are held for review, even if both are valid JSON.
func Next(s Snapshot, head Revision) (Revision, error) {
	if !ValidHash(s.Scope) || (s.Kind != "missing" && s.Kind != "regular" && s.Kind != "legacy") || !ValidDocument(s.Data) {
		return head, ErrJSON
	}
	if s.Common.Scope != "" && s.Common.Scope != s.Scope {
		return head, ErrScope
	}
	if s.Common.Scope == "" && head.Number == 0 && s.LegacyDigest != "" {
		// A fresh checkout has no historical choices to import. Install the
		// project seed and its receipt so subsequent edits have a known base.
		if s.Kind == "missing" {
			return head, nil
		}
		if s.Kind != "regular" || !s.Reviewed {
			return head, ErrLegacy
		}
		return Revision{Number: 1, Data: s.Data}, nil
	}
	if bytes.Equal(s.Data, head.Data) {
		// Even removing a virgin seed is an explicit reset. Record it so a
		// detached pre-migration file cannot seed this project afterwards.
		if s.Kind == "missing" && s.Common.Scope != "" && head.Number == 0 {
			return Revision{Number: 1, Data: s.Data}, nil
		}
		return head, nil
	}
	if s.Common.Scope == "" {
		if s.Kind == "missing" || (s.Kind == "legacy" && emptyObject(s.Data)) {
			return head, nil
		}
		if head.Number != 0 {
			return head, ErrConflict
		}
	} else {
		if Hash(s.Data) == s.Common.Digest && s.Kind != "missing" {
			return head, nil
		}
		if s.Common.Revision != head.Number || s.Common.Digest != Hash(head.Data) {
			return head, ErrConflict
		}
	}
	return Revision{Number: head.Number + 1, Data: s.Data}, nil
}
