// Package questions composes the optional question sources supported by Fleet.
// A registry is immutable after construction and can be shared across polls.
package questions

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
)

// QuestionSource is a compiled-in observer. ID is the stable agent tool key.
// Scripts run in the instance user's existing backend exec. AnyLiveScript
// succeeds only for an unanswered question with a verified live owner.
// VisitScript reports only episodes belonging to the given visit and session.
// Each line is "rawID %pane active|seen"; retain recent resolved episodes so
// fast answers survive polling gaps. TargetScript must verify the exact still
// unanswered owner and terminal, including process/pane reuse, at attach time.
// All three probes are read-only, bounded, silent on failure and carry no text
// from the question, answer or conversation.
type QuestionSource interface {
	ID() string
	AnyLiveScript() string
	VisitScript(dir, session string) string
	TargetScript(session, pane, rawID string) string
}

type Registry struct {
	sources []QuestionSource
}

var sourceID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
var rawID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var paneID = regexp.MustCompile(`^%[0-9]{1,20}$`)

func NewRegistry(sources ...QuestionSource) Registry {
	sources = slices.Clone(sources)
	for _, s := range sources {
		if !sourceID.MatchString(s.ID()) {
			panic("invalid question source ID")
		}
	}
	slices.SortFunc(sources, func(a, b QuestionSource) int { return strings.Compare(a.ID(), b.ID()) })
	for i := 1; i < len(sources); i++ {
		if sources[i-1].ID() == sources[i].ID() {
			panic("duplicate question source ID: " + sources[i].ID())
		}
	}
	return Registry{sources}
}

// InstanceSnapshotKey identifies the verified source list in a backend capture.
const InstanceSnapshotKey = "fleet-question-sources"

// CaptureScript emits a single authoritative trailer after pane/file captures,
// including an empty body when no source is asking. Earlier bytes from the
// terminal can never leave an active source behind in the file map.
func (r Registry) CaptureScript(fileMarker, hookMissingMarker string) string {
	if len(r.sources) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "printf '%%s\\n' %s\n", shellquote.Single(fileMarker+InstanceSnapshotKey))
	for _, s := range r.sources {
		fmt.Fprintf(&b, "if (\n%s\n) >/dev/null 2>&1; then printf '%%s\\n' %s; fi\n", s.AnyLiveScript(), shellquote.Single(s.ID()))
	}
	// Sources using Fleet's existing hook installer may request its normal
	// repair after an upgrade. No registered sources means no such probe.
	for _, s := range r.sources {
		if install, ok := s.(interface{ MissingHookScript() string }); ok {
			fmt.Fprintf(&b, "if (\n%s\n) >/dev/null 2>&1; then printf '%%s\\n' %s; fi\n", install.MissingHookScript(), shellquote.Single(hookMissingMarker))
		}
	}
	return b.String()
}

// FirstActive selects the lexical-first registered source. A transient
// detector result for another tool cannot hide a verified question.
func (r Registry) FirstActive(files map[string]string) string {
	owners := strings.Fields(files[InstanceSnapshotKey])
	for _, s := range r.sources {
		if slices.Contains(owners, s.ID()) {
			return s.ID()
		}
	}
	return ""
}

// VisitScript prefixes each normalized line with its trusted source. An
// unsuccessful probe cannot publish a partial open or impersonate another
// source. At most 128 ID-only observations per source cross the backend.
func (r Registry) VisitScript(dir, session string) string {
	var b strings.Builder
	for _, s := range r.sources {
		fmt.Fprintf(&b, `if rows=$(
(
%s
) 2>/dev/null
) && [ -n "$rows" ]; then
  printf '%%s\n' "$rows" | LC_ALL=C awk -v source=%s '
    NF == 3 && length($1) <= 128 && $1 ~ /^[a-zA-Z0-9_-]+$/ &&
    length($2) <= 21 && $2 ~ /^%%[0-9]+$/ && ($3 == "active" || $3 == "seen") {
      print source ":" $1, $2, $3
      if (++count == 128) exit
    }'
fi
`, s.VisitScript(dir, session), shellquote.Single(s.ID()))
	}
	return b.String()
}

type Question struct {
	ID     string // source-qualified stable episode ID
	Pane   string
	Active bool
}

func (r Registry) owner(id string) (QuestionSource, string) {
	name, raw, qualified := strings.Cut(id, ":")
	if qualified {
		if rawID.MatchString(raw) {
			for _, s := range r.sources {
				if s.ID() == name {
					return s, raw
				}
			}
		}
		return nil, ""
	}
	// Only an adapter that actually issued old unqualified IDs can claim
	// one. Ambiguous or removed legacy owners always fail closed.
	var owner QuestionSource
	if rawID.MatchString(id) {
		for _, s := range r.sources {
			if legacy, ok := s.(interface{ LegacyID(string) bool }); ok && legacy.LegacyID(id) {
				if owner != nil {
					return nil, ""
				}
				owner = s
			}
		}
	}
	return owner, id
}

func (r Registry) CanonicalID(id string) string {
	s, raw := r.owner(id)
	if s == nil {
		return ""
	}
	return s.ID() + ":" + raw
}

func (r Registry) Parse(output string) []Question {
	var result []Question
	byID := make(map[string]int)
	for line := range strings.SplitSeq(output, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && strings.Contains(f[0], ":") && r.CanonicalID(f[0]) != "" &&
			paneID.MatchString(f[1]) && (f[2] == "active" || f[2] == "seen") {
			q := Question{ID: f[0], Pane: f[1], Active: f[2] == "active"}
			if i, ok := byID[q.ID]; ok {
				// Retain one history entry, but never offer a terminal
				// action when observations of its owner disagree.
				if result[i] != q {
					result[i].Active = false
				}
				continue
			}
			byID[q.ID] = len(result)
			result = append(result, q)
		}
	}
	return result
}

func (r Registry) TargetScript(session, pane, id string) string {
	s, raw := r.owner(id)
	if s != nil && session != "" && paneID.MatchString(pane) {
		if guard := s.TargetScript(session, pane, raw); guard != "" {
			return guard
		}
	}
	return "false"
}
