package tap

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"net/http"
	"strconv"
	"strings"
)

// Only the client half of TCP is available. Never depend on HTTP/2 header
// compression state: we often join after the connection was established.
// Export is unary, so one gRPC message fits in a stream's DATA frames.
type parser struct {
	mode     protocol
	buf      []byte
	http1    *request
	streams  map[uint32][]byte
	buffered int // allocated body capacities, across every active HTTP/2 stream

	endpoints Record
	emit      func(Record)
	miss      func()
}

type protocol uint8

const (
	start protocol = iota
	hunt
	http1
	http2
	encrypted
	maxHeaders = 64 << 10
	preface    = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
)

type request struct {
	signal  string
	length  int
	chunked bool
	body    []byte
}

func (p *parser) gap() {
	p.mode, p.buf, p.http1, p.streams, p.buffered = hunt, nil, nil, nil, 0
	p.miss()
}

func (p *parser) export(signal string, body []byte) {
	if len(body) == 0 {
		return
	}
	if len(body) > MaxBody {
		p.miss()
		return
	}
	if signal == "json" {
		if !bytes.HasPrefix(body, []byte{0x1f, 0x8b}) && !bytes.Contains(body, []byte(`"resourceSpans"`)) && !bytes.Contains(body, []byte(`"resourceLogs"`)) {
			return
		}
		signal = ""
	}
	r := p.endpoints
	r.Signal, r.Body = signal, body
	p.emit(r)
}

func (p *parser) feed(data []byte) {
	if p.mode == encrypted {
		return
	}
	borrowed := len(p.buf) == 0
	if borrowed {
		// Parse directly out of the packet ring, owning only a partial
		// header or frame that has to survive the return to the kernel.
		p.buf = data
	} else {
		p.buf = append(p.buf, data...)
	}
	before := len(p.buf)
	defer func() {
		// Release the consumed prefix too. A partial header following
		// a large chunk mustn't pin that entire allocation until more
		// packets arrive on this connection.
		if len(p.buf) == 0 {
			p.buf = nil
		} else if borrowed || len(p.buf) < before {
			p.buf = bytes.Clone(p.buf)
		}
	}()
	for len(p.buf) > 0 {
		if len(p.buf)+p.buffered > maxBuffered {
			p.gap()
			return
		}
		switch p.mode {
		case start:
			switch {
			case len(p.buf) < 5:
				return
			case p.buf[0] == 0x16 && p.buf[1] == 3:
				p.tls()
			case bytes.HasPrefix(p.buf, []byte("POST ")):
				p.mode = http1
			case bytes.HasPrefix(p.buf, []byte(preface)):
				p.mode, p.buf = http2, p.buf[len(preface):]
			case len(p.buf) < len(preface):
				return
			default:
				p.mode = hunt
			}
		case hunt:
			if !p.sync() {
				return
			}
		case http1:
			if !p.readRequest() {
				return
			}
		case http2:
			if !p.readFrame() {
				return
			}
		}
	}
}

func (p *parser) tls() {
	r := p.endpoints
	r.TLS = true
	p.emit(r)
	p.mode, p.buf = encrypted, nil
}

// Search inside a segment too. After a real gap the next keep-alive request
// can be anywhere, or a new header might straddle two TCP segments.
func (p *parser) sync() bool {
	b := p.buf
	if len(b) >= 5 && (b[0] == 0x16 || b[0] == 0x17) && b[1] == 3 && b[2] == 3 && binary.BigEndian.Uint16(b[3:]) <= 18432 {
		p.tls()
		return false
	}
	for i := 0; i+5 <= len(b); i++ {
		if bytes.HasPrefix(b[i:], []byte("POST ")) {
			p.buf, p.mode = b[i:], http1
			return true
		}
		if bytes.HasPrefix(b[i:], []byte(preface)) {
			p.buf, p.mode = b[i+len(preface):], http2
			return true
		}
		// Begin at HEADERS and require a second plausible frame at
		// exactly the advertised offset. Random payloads contain many
		// believable single frame lengths.
		if b[i+3] != 1 || len(b)-i < 9 {
			continue
		}
		n, ok := frameLength(b[i:])
		j := i + 9 + n
		if !ok || n > maxHeaders || j+9 > len(b) {
			continue
		}
		if _, ok := frameLength(b[j:]); ok {
			p.buf, p.mode = b[i:], http2
			return true
		}
	}
	if len(b) > maxHeaders+18 {
		p.buf = b[len(b)-maxHeaders-18:]
	}
	return false
}

func (p *parser) readRequest() bool {
	if p.http1 == nil {
		end := bytes.Index(p.buf, []byte("\r\n\r\n"))
		if end < 0 && len(p.buf) <= maxHeaders {
			return false
		}
		if end < 0 || end > maxHeaders {
			p.gap()
			return false
		}
		req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(p.buf[:end+4])))
		if err != nil || req.ContentLength > MaxBody {
			p.buf = p.buf[1:]
			p.mode = hunt
			p.miss()
			return true
		}
		// Parse the headers only. Stream the body from subsequent feeds.
		_ = req.Body.Close()
		q := &request{length: int(req.ContentLength), chunked: len(req.TransferEncoding) != 0}
		mime, _, _ := strings.Cut(req.Header.Get("Content-Type"), ";")
		mime = strings.ToLower(strings.TrimSpace(mime))
		switch {
		case req.Method != http.MethodPost || strings.HasSuffix(req.URL.Path, "/metrics"):
			q.signal = "skip"
		case strings.HasSuffix(req.URL.Path, "/traces"):
			q.signal = "traces"
		case strings.HasSuffix(req.URL.Path, "/logs"):
			q.signal = "logs"
		case mime == "application/x-protobuf" || mime == "application/protobuf":
			// Signal-specific endpoint settings can override the path.
		case mime == "application/json":
			q.signal = "json"
		default:
			q.signal = "skip"
		}
		p.http1, p.buf = q, p.buf[end+4:]
	}
	q := p.http1
	if !q.chunked {
		if q.length < 0 {
			p.gap()
			return false
		}
		if q.signal != "skip" && q.body == nil {
			q.body = make([]byte, 0, q.length)
			p.buffered = cap(q.body)
		}
		take := min(q.length, len(p.buf))
		if q.signal != "skip" {
			q.body = append(q.body, p.buf[:take]...)
		}
		p.buf = p.buf[take:]
		q.length -= take
		if q.length > 0 {
			return false
		}
		p.export(q.signal, q.body)
		p.http1, p.buffered = nil, 0
		return true
	}
	end := bytes.Index(p.buf, []byte("\r\n"))
	if end < 0 && len(p.buf) <= maxHeaders {
		return false
	}
	if end <= 0 || end > maxHeaders {
		p.gap()
		return false
	}
	size, _, _ := bytes.Cut(p.buf[:end], []byte(";"))
	n, err := strconv.ParseUint(string(size), 16, 32)
	if err != nil || n > uint64(MaxBody-len(q.body)) {
		p.gap()
		return false
	}
	if n == 0 {
		// The last chunk can be followed by trailers.
		i := bytes.Index(p.buf[end:], []byte("\r\n\r\n"))
		if i < 0 {
			if len(p.buf) > maxHeaders {
				p.gap()
			}
			return false
		}
		p.export(q.signal, q.body)
		p.buf, p.http1, p.buffered = p.buf[end+i+4:], nil, 0
		return true
	}
	next := end + 2 + int(n)
	if len(p.buf) < next+2 {
		return false
	}
	if string(p.buf[next:next+2]) != "\r\n" {
		p.gap()
		return false
	}
	if q.signal != "skip" {
		q.body = append(q.body, p.buf[end+2:next]...)
	}
	p.buffered = cap(q.body)
	p.buf = p.buf[next+2:]
	return true
}

// frameLength checks a complete 9-byte header from a client.
func frameLength(b []byte) (int, bool) {
	n := int(b[0])<<16 | int(b[1])<<8 | int(b[2])
	f, id := b[4], binary.BigEndian.Uint32(b[5:9])
	// DATA can use the whole negotiated 24-bit frame size. Bound the
	// assembled request across frames, separately from control frames.
	if id>>31 != 0 || n > 1<<20 && b[3] != 0 {
		return 0, false
	}
	odd := id&1 != 0
	switch b[3] {
	case 0: // DATA
		return n, odd && f&^9 == 0
	case 1: // HEADERS
		return n, odd && n > 0 && f&^0x2d == 0
	case 2:
		return n, odd && n == 5
	case 3:
		return n, odd && n == 4
	case 4:
		return n, id == 0 && n%6 == 0 && f&^1 == 0
	case 6:
		return n, id == 0 && n == 8 && f&^1 == 0
	case 7:
		return n, id == 0 && n >= 8
	case 8:
		return n, n == 4 && f == 0
	case 9:
		return n, odd && f&^4 == 0
	}
	return 0, false
}

func (p *parser) readFrame() bool {
	if len(p.buf) < 9 {
		return false
	}
	n, ok := frameLength(p.buf)
	if !ok {
		tail := p.buf[1:]
		p.gap()
		p.buf = tail
		return true
	}
	if len(p.buf) < 9+n {
		return false
	}
	t, flags, id := p.buf[3], p.buf[4], binary.BigEndian.Uint32(p.buf[5:9])
	data := p.buf[9 : 9+n]
	p.buf = p.buf[9+n:]
	switch t {
	case 1:
		if p.streams == nil {
			p.streams = make(map[uint32][]byte)
		}
		if len(p.streams) >= 512 {
			p.gap()
			return false
		}
		if _, exists := p.streams[id]; !exists {
			p.streams[id] = nil
		}
	case 0:
		body, known := p.streams[id]
		if !known { // tail of a stream already in flight when we joined
			return true
		}
		if flags&8 != 0 {
			if len(data) == 0 || int(data[0]) >= len(data) {
				p.gap()
				return false
			}
			data = data[1 : len(data)-int(data[0])]
		}
		if len(body)+len(data) > MaxBody+5 {
			p.miss()
			p.buffered -= cap(body)
			delete(p.streams, id)
			return true
		}
		// Large unary exports are interleaved. Growing each body on every
		// DATA frame can cost many times its size in copying and GC. Charge
		// the entire reservation to the same budget as all other flows.
		p.buffered -= cap(body)
		if len(body) == 0 && len(data) >= 5 && data[0] <= 1 {
			n := binary.BigEndian.Uint32(data[1:5])
			if n <= MaxBody && int(n)+5 >= len(data) {
				if p.buffered+int(n)+5 > maxBuffered {
					p.gap()
					return false
				}
				body = make([]byte, 0, int(n)+5)
			}
		}
		body = append(body, data...)
		p.buffered += cap(body)
		p.streams[id] = body
	}
	if t == 3 || (t == 0 || t == 1) && flags&1 != 0 {
		body := p.streams[id]
		p.buffered -= cap(body)
		delete(p.streams, id)
		if len(body) > 0 {
			switch {
			case t == 3:
				p.miss()
			case len(body) >= 5 && body[0] <= 1 && binary.BigEndian.Uint32(body[1:]) == uint32(len(body)-5):
				p.export("", body[5:])
			case body[0] > 1: // HTTP/protobuf or JSON over h2c
				p.export("", body)
			default:
				p.miss()
			}
		}
	}
	return true
}
