package appview

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Limit before sending over stdio. Even if JSON escapes every character,
// a line fits easily in a frame.
const maxLogChars = 16_384

type logSource struct {
	multiplex bool
	started   time.Time // Docker includes earlier runs in the same stream
	previous  bool      // Kubernetes exposes the previous run separately
	kube      bool
}

// readLogStream consumes a timestamped HTTP body whose request owns ctx.
// Docker without a TTY wraps each write in an 8-byte header. A write can
// split a line (even a rune) or contain several lines. Keep stdout and
// stderr independent, and never allocate the size a header claims.
func readLogStream(ctx context.Context, r io.Reader, source logSource, emit func(*fleetgrpc.AppLogLine)) error {
	var (
		stream    byte
		remaining uint32
		lines     [2]logBuffer
		header    [8]byte
		buf       [16 << 10]byte
	)
	readErr := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("could not read container logs")
	}
	for ctx.Err() == nil {
		if source.multiplex && remaining == 0 {
			_, err := io.ReadFull(r, header[:])
			if err == io.EOF {
				break
			}
			if err != nil || (header[0] != 1 && header[0] != 2) || header[1]|header[2]|header[3] != 0 {
				return readErr()
			}
			stream = header[0] - 1
			remaining = binary.BigEndian.Uint32(header[4:])
			if remaining == 0 {
				continue
			}
		}
		p := buf[:]
		if source.multiplex {
			p = p[:min(remaining, uint32(len(p)))]
		}
		n, err := r.Read(p)
		if source.multiplex {
			remaining -= uint32(n)
		}
		for p = p[:n]; len(p) > 0 && ctx.Err() == nil; {
			line, rest, newline := bytes.Cut(p, []byte{'\n'})
			lines[stream].append(line)
			if newline && !lines[stream].flush(source, emit) {
				return readErr()
			}
			p = rest
		}
		if err == io.EOF && remaining == 0 {
			break
		}
		if err != nil {
			return readErr()
		}
	}
	for i := range lines {
		if ctx.Err() == nil && len(lines[i].buf) != 0 && !lines[i].flush(source, emit) {
			return readErr()
		}
	}
	return ctx.Err()
}

type logBuffer struct {
	buf      []byte
	cut      uint64
	levels   logLevels
	previous bool
}

func (b *logBuffer) append(p []byte) {
	// Space for the timestamp plus the longest UTF-8 representation.
	n := min(len(p), 64+maxLogChars*utf8.UTFMax-len(b.buf))
	b.buf = append(b.buf, p[:n]...)
	if n == len(p) {
		return
	}
	for _, c := range p[n:] {
		if utf8.RuneStart(c) {
			b.cut++
		}
	}
}

func (b *logBuffer) flush(source logSource, emit func(*fleetgrpc.AppLogLine)) bool {
	text := string(b.buf)
	var at time.Time
	if stamp, rest, ok := strings.Cut(text, " "); ok && len(stamp) <= 40 {
		if t, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			at, text = t, rest
		}
	}
	if at.IsZero() {
		// A kubelet can return HTTP 200 with an unframed runtime error
		// when the old container was collected. Never emit it as a log.
		if source.kube {
			return false
		}
		at = time.Now()
	}
	text = strings.TrimRight(plainText(text), " \t")
	previous := source.previous || at.Before(source.started)
	if b.previous != previous {
		b.levels = logLevels{}
	}
	level := b.levels.level(text)
	text, cut := limitLog(text)
	emit(&fleetgrpc.AppLogLine{
		Time: at.UnixMilli(), Level: level, Text: text, Cut: uint32(min(b.cut+uint64(cut), 1<<32-1)),
		TraceId: logTraceID(text), Previous: previous,
	})
	b.buf = b.buf[:0]
	b.cut = 0
	b.previous = previous
	return true
}

// Count characters, not bytes, in both container logs and OTLP bodies.
func limitLog(text string) (string, int) {
	if len(text) <= maxLogChars {
		return text, 0
	}
	n := 0
	for i := range text {
		if n == maxLogChars {
			return text[:i], utf8.RuneCountInString(text[i:])
		}
		n++
	}
	return text, 0
}

var traceField = regexp.MustCompile(`(?i)\b(?:trace[._-]?id|traceparent)["']?\s*[:=]\s*["']?(?:[a-f0-9]{2}-)?([a-f0-9]{32})\b`)

func logTraceID(text string) string {
	if m := traceField.FindStringSubmatch(text); m != nil && strings.Trim(m[1], "0") != "" {
		return strings.ToLower(m[1])
	}
	return ""
}
