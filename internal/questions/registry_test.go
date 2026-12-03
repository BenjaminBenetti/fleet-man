package questions

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/claudequestion"
)

// A provider with no Claude ID convention, metadata format or hook.
type testSource struct{ id string }

func (s testSource) ID() string                      { return s.id }
func (testSource) AnyLiveScript() string             { return "true" }
func (testSource) VisitScript(string, string) string { return "printf '%s\\n' 'one %1 active'" }
func (s testSource) TargetScript(session, pane, id string) string {
	return s.id + " " + id + " " + pane
}

func TestSourceIdentityAndLegacy(t *testing.T) {
	const raw = "0123456789abcdef0123456789abcdef"
	reg := NewRegistry(testSource{"fixture"}, claudequestion.Source{})
	if reg.CanonicalID(raw) != "claude:"+raw || reg.CanonicalID("fixture:"+raw) != "fixture:"+raw {
		t.Fatal("equal raw IDs must retain independent owners")
	}
	if guard := reg.TargetScript("left", "%1", "fixture:"+raw); guard != "fixture "+raw+" %1" {
		t.Fatalf("wrong adapter or raw ID: %q", guard)
	}
	if NewRegistry(testSource{"fixture"}).CanonicalID(raw) != "" || reg.TargetScript("left", "%1", "removed:"+raw) != "false" {
		t.Fatal("an unregistered owner was reassigned")
	}
}

type reportingSource struct {
	testSource
	report string
}

func (s reportingSource) VisitScript(string, string) string { return s.report }

func TestVisitObservationsAreBoundedAndOwnedByTheirReporter(t *testing.T) {
	// Both providers' local IDs are deliberately identical. One tries to
	// print a qualified ID of its own, and one fails partway through a probe.
	reg := NewRegistry(
		reportingSource{testSource{"second"}, `printf '%s\n' 'same %2 seen' 'first:spoof %3 active'`},
		reportingSource{testSource{"first"}, `printf '%s\n' 'same %1 active'`},
		reportingSource{testSource{"failed"}, `printf '%s\n' 'same %3 active'; exit 1`},
	)
	out, err := exec.Command("sh", "-c", reg.VisitScript("visit", "terminal")).Output()
	if err != nil {
		t.Fatal(err)
	}
	want := []Question{{ID: "first:same", Pane: "%1", Active: true}, {ID: "second:same", Pane: "%2", Active: false}}
	if got := reg.Parse(string(out)); !slices.Equal(got, want) || strings.Contains(string(out), "spoof") {
		t.Fatalf("unexpected observations: %q", out)
	}
	many := NewRegistry(reportingSource{testSource{"many"}, `i=0; while [ "$i" -lt 150 ]; do echo "$i %0 seen"; i=$((i+1)); done`})
	out, err = exec.Command("sh", "-c", many.VisitScript("visit", "terminal")).Output()
	if err != nil || len(many.Parse(string(out))) != 128 {
		t.Fatalf("bounded source returned %d bytes, %v", len(out), err)
	}
}

func TestRepeatedAndConflictingObservations(t *testing.T) {
	reg := NewRegistry(testSource{"one"})
	got := reg.Parse("one:same %0 active\none:same %0 active\none:moved %1 active\none:moved %2 active\none:ended %3 seen\none:ended %3 active")
	want := []Question{{ID: "one:same", Pane: "%0", Active: true}, {ID: "one:moved", Pane: "%1"}, {ID: "one:ended", Pane: "%3"}}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected owners: %+v", got)
	}
}

func TestRegistryPrecedenceAndAbsentSources(t *testing.T) {
	sources := []QuestionSource{testSource{"second"}, testSource{"first"}}
	reg := NewRegistry(sources...)
	sources[1] = testSource{"different"}
	files := map[string]string{InstanceSnapshotKey: "unknown\nsecond\nfirst"}
	if reg.FirstActive(files) != "first" {
		t.Fatal("wrong owner for simultaneous questions")
	}
	empty := NewRegistry()
	if empty.FirstActive(files) != "" || empty.VisitScript("visit", "session") != "" || empty.CaptureScript("file", "repair") != "" {
		t.Fatal("absent sources added question traffic or activity")
	}
}
