// Package tap copies plaintext OTLP requests from a network namespace.
// It does no logging and keeps no history. The daemon owns the only store.
package tap

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
)

const (
	MaxBody    = 16 << 20
	maxHeader  = 4096
	windowSize = 64 << 10
)

// Record carries one request, still compressed. No HTTP headers, URLs or
// query parameters cross the pipe. TLS and loss are signalled without data.
type Record struct {
	Source      netip.Addr
	Destination netip.AddrPort
	Node        string `json:",omitempty"`
	Signal      string `json:",omitempty"` // HTTP path hint, not available mid-stream on gRPC
	Ready       bool   `json:",omitempty"`
	Alive       bool   `json:",omitempty"`
	Drained     bool   `json:",omitempty"`
	DrainFailed bool   `json:",omitempty"`
	LostAlias   int64  `json:",omitempty"`
	DrainUntil  int64  `json:",omitempty"`
	TLS         bool   `json:",omitempty"`
	Missed      bool   `json:",omitempty"`
	Body        []byte `json:"-"`
}

// A length prefix lets us pass through large binary bodies without base64
// or an allocation based on an unchecked length from the remote helper.
func Write(w io.Writer, r *Record) error {
	h, err := json.Marshal(r)
	if err != nil || len(h) > maxHeader || len(r.Body) > MaxBody {
		return errors.New("invalid capture record")
	}
	p := make([]byte, 8, 8+len(h))
	binary.BigEndian.PutUint32(p, uint32(len(h)))
	binary.BigEndian.PutUint32(p[4:], uint32(len(r.Body)))
	if _, err := w.Write(append(p, h...)); err != nil {
		return err
	}
	if len(r.Body) != 0 {
		_, err = w.Write(r.Body)
	}
	return err
}

func Read(r io.Reader) (*Record, error) {
	var p [8]byte
	if _, err := io.ReadFull(r, p[:]); err != nil {
		return nil, err
	}
	n, size := binary.BigEndian.Uint32(p[:]), binary.BigEndian.Uint32(p[4:])
	if n == 0 || n > maxHeader || size > MaxBody {
		return nil, errors.New("invalid capture record size")
	}
	h := make([]byte, n)
	if _, err := io.ReadFull(r, h); err != nil {
		return nil, err
	}
	var rec Record
	if json.Unmarshal(h, &rec) != nil {
		return nil, errors.New("invalid capture record header")
	}
	rec.Body = make([]byte, size)
	_, err := io.ReadFull(r, rec.Body)
	return &rec, err
}

// Window is used at BOTH attach boundaries (docker run and docker exec).
// A frozen reader must leave little enough unconsumed output for Docker to
// drain it when the process exits. Otherwise even docker inspect can hang.
// One writer, one concurrent acknowledger. Cancellation interrupts a wait
// for credit independently of the lease goroutine closing the actual pipe.
type Window struct {
	ctx         context.Context
	w           io.Writer
	acks        chan uint64
	sent, acked uint64
}

func NewWindow(ctx context.Context, w io.Writer) *Window {
	return &Window{ctx: ctx, w: w, acks: make(chan uint64, 1)}
}

func (w *Window) Ack(n uint64) {
	select {
	case <-w.acks:
	default:
	}
	w.acks <- n
}

func (w *Window) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n := min(len(p), windowSize/4)
		for w.sent-w.acked+uint64(n) > windowSize {
			select {
			case <-w.ctx.Done():
				return total, w.ctx.Err()
			case a := <-w.acks:
				if a > w.sent {
					return total, errors.New("invalid stdout acknowledgement")
				}
				w.acked = max(w.acked, a)
			}
		}
		m, err := w.w.Write(p[:n])
		w.sent += uint64(m)
		total += m
		if err != nil {
			return total, err
		}
		if m < n {
			return total, io.ErrShortWrite
		}
		p = p[n:]
	}
	return total, nil
}

// Counter acknowledges bytes as they arrive, including partial records.
// Waiting for the whole record would deadlock on a body larger than 64 KiB.
type Counter struct {
	io.Reader
	Acks        chan uint64
	total, last uint64
}

func NewCounter(r io.Reader) *Counter {
	return &Counter{Reader: r, Acks: make(chan uint64, 1)}
}

func (r *Counter) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.total += uint64(n)
	if r.total-r.last >= windowSize/4 {
		select {
		case <-r.Acks:
		default:
		}
		r.Acks <- r.total
		r.last = r.total
	}
	return n, err
}
