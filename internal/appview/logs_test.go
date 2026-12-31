package appview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/iotest"
	"time"
	"unicode/utf8"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

func TestDockerLogFrames(t *testing.T) {
	var body bytes.Buffer
	const stamp = "2026-02-02T01:23:45.123456789Z "
	logFrame(&body, 1, stamp+"pass")
	logFrame(&body, 2, stamp+"oh no\n")
	logFrame(&body, 1, "word=abc\n"+stamp+"[warn] \xc3")
	logFrame(&body, 2, "")
	logFrame(&body, 1, "\xa9\n")
	logFrame(&body, 2, stamp+`{"level":"INFO","message":"prior error"}`+"\n")
	logFrame(&body, 1, stamp+"partial")

	var lines []*fleetgrpc.AppLogLine
	err := readLogStream(t.Context(), iotest.OneByteReader(&body), logSource{multiplex: true}, func(l *fleetgrpc.AppLogLine) { lines = append(lines, l) })
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ level, text string }{
		{"info", "oh no"},
		{"info", "password=abc"},
		{"warn", "[warn] é"},
		{"info", `{"level":"INFO","message":"prior error"}`},
		{"info", "partial"},
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d", len(lines), len(want))
	}
	at := time.Date(2026, 2, 2, 1, 23, 45, 123000000, time.UTC).UnixMilli()
	for i, l := range lines {
		if l.Time != at || l.Level != want[i].level || l.Text != want[i].text || l.Cut != 0 {
			t.Errorf("line %d = %v, want %v at %d", i, l, want[i], at)
		}
	}
}

func TestPlainContainerLogs(t *testing.T) {
	const logs = "2026-02-02T01:23:45Z \x1b[1;33mDEBUG\x1b[0m \xff\x00\u202e \r\n" +
		"2026-02-02T01:23:46Z -----BEGIN RSA PRIVATE KEY-----\n" +
		"2026-02-02T01:23:47Z MIIE\n" +
		"2026-02-02T01:23:48Z -----END RSA PRIVATE KEY-----\n" +
		"2026-02-02T01:23:49Z fatal: missing config\n" +
		"{\"level\":40,\"msg\":\"slow\"}"
	var lines []string
	err := readLogStream(t.Context(), strings.NewReader(logs), logSource{}, func(l *fleetgrpc.AppLogLine) {
		lines = append(lines, l.Level+" "+l.Text)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(lines, "\n"), "debug DEBUG � \ninfo -----BEGIN RSA PRIVATE KEY-----\ninfo MIIE\ninfo -----END RSA PRIVATE KEY-----\nerror fatal: missing config\nwarn {\"level\":40,\"msg\":\"slow\"}"; got != want {
		t.Errorf("logs = %q, want %q", got, want)
	}
}

func TestLinesAfterLogLimit(t *testing.T) {
	// The cut suffix spans two reads. Each following line must still
	// arrive independently, even when the previous line opened a key.
	input := strings.Repeat("x", (5<<14)-10) + "-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----\nafter"
	var lines []string
	err := readLogStream(t.Context(), strings.NewReader(input), logSource{}, func(l *fleetgrpc.AppLogLine) {
		lines = append(lines, l.Text)
	})
	if err != nil || len(lines) != 4 || lines[1] != "MIIE" || lines[2] != "-----END PRIVATE KEY-----" || lines[3] != "after" {
		t.Fatalf("got %d lines, err = %v", len(lines), err)
	}
}

func TestLongContainerLog(t *testing.T) {
	for _, char := range []string{"<", "é", "界", "🍎"} {
		const size = 1_000_000
		input := "2026-02-02T01:23:45Z " + strings.Repeat(char, size) + "\nnext\n"
		var lines []*fleetgrpc.AppLogLine
		err := readLogStream(t.Context(), strings.NewReader(input), logSource{}, func(l *fleetgrpc.AppLogLine) { lines = append(lines, l) })
		if err != nil || len(lines) != 2 || lines[1].Text != "next" {
			t.Fatalf("long %s log: got %d lines, err = %v", char, len(lines), err)
		}
		l := lines[0]
		if !utf8.ValidString(l.Text) || l.Text != strings.Repeat(char, maxLogChars) || l.Cut != size-maxLogChars {
			t.Errorf("long %s log: kept %d chars, cut %d", char, utf8.RuneCountInString(l.Text), l.Cut)
		}
		if encoded, err := json.Marshal(l); err != nil || len(encoded) > 100<<10 {
			t.Errorf("long %s log: JSON is %d bytes, err = %v", char, len(encoded), err)
		}
	}
}

func TestLogErrorsAreOpaque(t *testing.T) {
	emit := func(*fleetgrpc.AppLogLine) { t.Error("malformed log emitted") }
	for _, input := range []string{"\x01\x00", "\x03\x00\x00\x00\x00\x00\x00\x06secret", "\x01\x00\x00\x00\xff\xff\xff\xffsecret"} {
		if err := readLogStream(t.Context(), strings.NewReader(input), logSource{multiplex: true}, emit); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("malformed frame returned %v", err)
		}
	}
	if err := readLogStream(t.Context(), iotest.ErrReader(errors.New("secret")), logSource{}, emit); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("read failure returned %v", err)
	}
}

func TestLogCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n := 0
	err := readLogStream(ctx, strings.NewReader("first\nsecond\n"), logSource{}, func(*fleetgrpc.AppLogLine) {
		n++
		cancel()
	})
	if n != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %d lines, err = %v", n, err)
	}
}

func TestDockerPreviousLogBoundary(t *testing.T) {
	started := time.Date(2026, 1, 2, 3, 4, 5, 900, time.UTC)
	logs := "2026-01-02T03:04:05.000000899Z last\n2026-01-02T03:04:05.000000900Z first\n"
	var lines []*fleetgrpc.AppLogLine
	err := readLogStream(t.Context(), strings.NewReader(logs), logSource{started: started}, func(l *fleetgrpc.AppLogLine) { lines = append(lines, l) })
	if err != nil || len(lines) != 2 || !lines[0].Previous || lines[1].Previous {
		t.Fatalf("two runs in a millisecond: %v, %v", lines, err)
	}
}
