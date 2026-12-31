package desktop

import (
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestGNOMEClipboardOffer(t *testing.T) {
	const event = mutterRemote + ".Session.SelectionOwnerChanged"
	s := &gnomeSelection{path: "/session/1", signals: make(chan *dbus.Signal, 8)}
	// The D-Bus wire signature on Mutter 49 is (as), which godbus
	// decodes as an array of strings inside a one-element []any.
	offer := func(types ...string) []any {
		return []any{map[string]dbus.Variant{
			"mime-types": dbus.MakeVariantWithSignature([]any{types}, dbus.ParseSignatureMust("(as)")),
		}}
	}
	text := offer("text/plain;charset=utf-8")
	s.signals <- &dbus.Signal{Path: "/session/2", Name: event, Body: text}
	s.signals <- &dbus.Signal{Path: s.path, Name: "unrelated", Body: text}
	s.signals <- &dbus.Signal{Path: s.path, Name: event, Body: []any{map[string]dbus.Variant{}}}
	s.signals <- &dbus.Signal{Path: s.path, Name: event, Body: offer()}
	if s.Changed() {
		t.Fatal("reported an unrelated event or cleared selection as a new offer")
	}
	for range 2 {
		s.signals <- &dbus.Signal{Path: s.path, Name: event, Body: text}
		if !s.Changed() || s.Changed() {
			t.Fatal("each fresh selection must count once, even with the same formats")
		}
	}
	close(s.signals)
	if s.Changed() {
		t.Fatal("disconnect reported as a copy")
	}
}
