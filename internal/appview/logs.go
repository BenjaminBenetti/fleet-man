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
			if newline && !lines[stream].flush(stream == 1, source, emit) {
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
		if ctx.Err() == nil && len(lines[i].buf) != 0 && !lines[i].flush(i == 1, source, emit) {
			return readErr()
		}
	}
	return ctx.Err()
}

type logBuffer struct {
	buf        []byte
	cut        uint64
	inKey      bool
	pending    bool
	tail       []byte
	lastMarker string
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
	// A discarded suffix can still begin or end a multi-line private key.
	// Overlap reads by the longest possible PEM marker.
	const overlap = 80
	if b.tail == nil {
		b.tail = append(b.tail, b.buf[len(b.buf)-overlap:]...)
	}
	b.tail = append(b.tail, p[n:]...)
	for _, m := range pemRE.FindAllSubmatch(b.tail, -1) {
		b.lastMarker = string(m[1])
	}
	b.tail = append(b.tail[:0], b.tail[len(b.tail)-overlap:]...)
}

func (b *logBuffer) flush(stderr bool, source logSource, emit func(*fleetgrpc.AppLogLine)) bool {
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
	inside := b.inKey
	text, b.inKey = maskPrivateKeys(plainText(text), inside)
	if b.lastMarker != "" {
		b.inKey = strings.EqualFold(b.lastMarker, "BEGIN")
	}
	next := pendingSecret(text)
	if b.pending {
		// A pretty-printed JSON value can follow its key in the next
		// timestamped line. Never join stdout and stderr.
		next = strings.TrimSpace(text) == ""
		text = hidden
	} else {
		text = maskDetails(maskValues(strings.TrimRight(text, " \t")))
	}
	if n := utf8.RuneCountInString(text); n > maxLogChars {
		b.cut += uint64(n - maxLogChars)
		i := 0
		for range maxLogChars {
			_, width := utf8.DecodeRuneInString(text[i:])
			i += width
		}
		text = text[:i]
	}
	if !inside || text != "" {
		emit(&fleetgrpc.AppLogLine{
			Time: at.UnixMilli(), Level: logLevel(text, stderr), Text: text, Cut: uint32(min(b.cut, 1<<32-1)),
			TraceId:  logTraceID(text),
			Previous: source.previous || at.Before(source.started),
		})
	}
	*b = logBuffer{buf: b.buf[:0], inKey: b.inKey, pending: next}
	return true
}

var (
	traceField = regexp.MustCompile(`(?i)\b(?:trace[._-]?id|traceparent)["']?\s*[:=]\s*["']?(?:[a-f0-9]{2}-)?([a-f0-9]{32})\b`)
	logField   = regexp.MustCompile(`(?i)\b(?:level|severity|lvl)["']?\s*[:=]\s*["']?(\w+)`)
	logWord    = regexp.MustCompile(`(?i)\b(debug|trace|info|warn(?:ing)?|err(?:or)?|fatal|panic|critical|failed)\b`)
)

func logTraceID(text string) string {
	if m := traceField.FindStringSubmatch(text); m != nil && strings.Trim(m[1], "0") != "" {
		return strings.ToLower(m[1])
	}
	return ""
}

func logLevel(text string, stderr bool) string {
	// An explicit level wins over any words in the message or the pipe
	// chosen by the program. Numeric levels here are the ones pino emits.
	level := logField.FindStringSubmatch(text)
	if level == nil {
		level = logWord.FindStringSubmatch(text)
	}
	if level != nil {
		switch strings.ToLower(level[1]) {
		case "trace", "debug", "10", "20":
			return "debug"
		case "info", "notice", "30":
			return "info"
		case "warn", "warning", "40":
			return "warn"
		case "err", "error", "fatal", "panic", "critical", "failed", "50", "60":
			return "error"
		}
	}
	if stderr {
		return "error"
	}
	return "info"
}
