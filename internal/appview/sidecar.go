package appview

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"
)

// In a DooD pod the PIDs in Docker inspect belong to the sidecar. Ask a
// networkless process there about just the visible, live containers. It
// never needs the Docker socket, a host mount, or a packet capability.
type socketProcess struct {
	ID  string
	PID int
}

type socketAddress struct {
	Index int
	Since time.Time
}

type socketQuery struct {
	Processes []socketProcess
	Owners    map[netip.Addr]socketAddress
}

type socketReply struct {
	Pairs   []connection
	Partial bool
}

func socketTargets(cs []container, owners ownership) *socketQuery {
	joined := make(map[string]bool)
	for _, c := range cs {
		if id, ok := strings.CutPrefix(c.Mode, "container:"); ok && isLive(c.Node) {
			joined[id] = true
		}
	}
	q := &socketQuery{Processes: make([]socketProcess, len(cs)), Owners: make(map[netip.Addr]socketAddress)}
	for ip, owner := range owners {
		if owner.index < 0 {
			continue
		}
		c := cs[owner.index]
		if c.PID <= 0 || joined[c.ID] {
			continue
		}
		q.Processes[owner.index] = socketProcess{c.ID, c.PID}
		q.Owners[ip] = socketAddress{owner.index, owner.since}
	}
	return q
}

func (q *socketQuery) sample(proc string) socketReply {
	cs := make([]container, len(q.Processes))
	for i, p := range q.Processes {
		if p.PID > 0 && len(p.ID) == 64 && dockerID.MatchString(p.ID) {
			cs[i].ID, cs[i].PID = p.ID, p.PID
		}
	}
	owners := make(ownership)
	for ip, o := range q.Owners {
		if o.Index >= 0 && o.Index < len(cs) {
			owners[ip] = ipOwner{index: o.Index, since: o.Since}
		}
	}
	tables := readTables(proc, cs, time.Now())
	var out socketReply
	for _, o := range owners {
		if tables[o.index].listeners == nil {
			out.Partial = true
		}
	}
	// One reply at a time, under 64 KiB even with full IPv6 addresses.
	seen := make(map[connection]bool)
	owners.connectionsBetween(tables, func(c connection) {
		if seen[c] {
			return
		}
		if len(seen) >= 640 {
			out.Partial = true
			return
		}
		seen[c] = true
		out.Pairs = append(out.Pairs, c)
	})
	return out
}

// RunSocketReader answers one request per Docker sample. With one request
// in flight, the next request is both the acknowledgement and the lease.
func RunSocketReader(in, out *os.File) error {
	reader := bufio.NewScanner(in)
	reader.Buffer(nil, 1<<20)
	for {
		expires := time.Now().Add(Lease)
		if in.SetReadDeadline(expires) != nil || !reader.Scan() {
			return nil
		}
		var q socketQuery
		if json.Unmarshal(reader.Bytes(), &q) != nil || out.SetWriteDeadline(expires) != nil {
			return errTap
		}
		if err := json.NewEncoder(out).Encode(q.sample("/proc")); err != nil {
			return errTap
		}
	}
}

type socketReader struct {
	cancel   context.CancelFunc
	requests chan *socketQuery
	current  *socketQuery
	reply    socketReply
}

type socketResult struct {
	reader *socketReader
	query  *socketQuery
	reply  socketReply
}

func (w *captureWatch) socketLinks(engine engineUpdate) map[link]bool {
	if w.reader == nil {
		return w.plan.links
	}
	links := make(map[link]bool)
	for _, c := range w.reader.reply.Pairs {
		c.add(links, engine.Containers, nil)
	}
	return links
}

func (w *captureWatch) sampleSidecar(engine engineUpdate) {
	if !engine.sidecar || engine.Engine != "own" || len(w.plan.owners) == 0 {
		w.readAfter = time.Time{}
		if w.reader != nil {
			w.reader.cancel()
			w.reader = nil
		}
		return
	}
	if time.Now().Before(w.readAfter) {
		w.plan.detail = socketFailure
		return
	}
	if w.reader == nil {
		ctx, cancel := context.WithCancel(w.ctx)
		reader := &socketReader{cancel: cancel, requests: make(chan *socketQuery, 1)}
		w.reader = reader
		w.wg.Go(func() {
			defer cancel()
			session := tapSession{api: engine.api, tapSpec: tapSpec{mode: "none", sockets: true}}
			_ = session.withTap(ctx, engine.userns, func(pipe io.ReadWriteCloser) error {
				in := bufio.NewScanner(&dockerStdout{r: pipe})
				out := json.NewEncoder(pipe)
				for {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case q := <-reader.requests:
						var reply socketReply
						if out.Encode(q) != nil || !in.Scan() || json.Unmarshal(in.Bytes(), &reply) != nil {
							return errTap
						}
						publisher(ctx, w.samples)(socketResult{reader, q, reply})
					}
				}
			})
			publisher(ctx, w.samples)(socketResult{reader: reader})
		})
	}
	r := w.reader
	q := socketTargets(engine.Containers, w.plan.owners)
	if r.current == nil || !slices.Equal(q.Processes, r.current.Processes) || !maps.Equal(q.Owners, r.current.Owners) {
		r.current = q
		r.reply = socketReply{}
	}
	select {
	case <-r.requests:
	default:
	}
	r.requests <- r.current
}

const socketFailure = "Fleet could not read connections in the Docker sidecar."

func (w *captureWatch) sampled(r socketResult) {
	if w.reader != r.reader {
		return
	}
	if r.query == nil {
		w.reader = nil
		w.readAfter = time.Now().Add(Lease)
		w.plan.detail = socketFailure
	} else if r.query == w.reader.current {
		w.reader.reply = r.reply
	}
}
