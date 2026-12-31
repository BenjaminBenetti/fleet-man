package tap

import (
	"bytes"
	"encoding/binary"
	"hash/maphash"
	"maps"
	"net/netip"
	"slices"
	"time"
)

// Scope is compiled into a socket filter and checked again on every packet.
// Entries are the actual senders, never an entire bridge or destination.
type Scope struct {
	Sources map[netip.Addr]string // address to visible node id
	Ports   []uint16
	// Host capture sees both sides of published-port translation.
	Host bool
	// Each sender may use its own custom OTLP ports. The socket filter
	// uses their union, reassembly must check the sender's actual set.
	BySource map[netip.Addr][]uint16
	// No exporter, collector or conventional listener has been found.
	// This affects the initial buffer size only, never the filter.
	Probing bool `json:",omitempty"`
}

func (s Scope) Equal(other Scope) bool {
	return s.Host == other.Host && s.Probing == other.Probing && maps.Equal(s.Sources, other.Sources) && slices.Equal(s.Ports, other.Ports) &&
		maps.EqualFunc(s.BySource, other.BySource, slices.Equal[[]uint16])
}

func (s Scope) Sender(ip netip.Addr, port uint16) string {
	ports := s.Ports
	if s.BySource != nil {
		ports = s.BySource[ip]
	}
	if !slices.Contains(ports, port) {
		return ""
	}
	return s.Sources[ip]
}

type flowKey struct {
	client, server netip.AddrPort
}

type segment struct {
	seq  uint32
	data []byte
}

type flow struct {
	parser
	next          uint32
	pending       []segment
	queued        int
	gapAt, active time.Time
}

type capture struct {
	scope  Scope
	flows  map[flowKey]*flow
	seed   maphash.Seed
	recent map[exportKey]destination
	bytes  int
	emit   func(Record)
	miss   func()
}

type exportKey struct {
	client netip.AddrPort
	digest uint64
}

type destination struct {
	server netip.AddrPort
	at     time.Time
}

// Docker can present the same stream twice, either side of destination
// translation. Suppress a second copy of the very same request from this
// client socket. Preserve repeated records on the original connection.
// Span identity in fleetd also covers retries and re-encoded requests.
func (c *capture) forward(k flowKey, now time.Time, r Record) {
	if c.scope.Host && len(r.Body) > 0 {
		key := exportKey{k.client, maphash.Bytes(c.seed, r.Body)}
		if prev, ok := c.recent[key]; ok && prev.server != k.server && now.Sub(prev.at) < 2*time.Second {
			return
		}
		if len(c.recent) >= 4096 {
			clear(c.recent)
		}
		c.recent[key] = destination{k.server, now}
	}
	c.emit(r)
}

func (c *capture) configure(s Scope) {
	c.scope = s
	if s.Host {
		c.seed, c.recent = maphash.MakeSeed(), make(map[exportKey]destination)
	}
	if c.flows == nil {
		c.flows = make(map[flowKey]*flow)
	}
	for k, f := range c.flows {
		if s.Sender(k.client.Addr(), k.server.Port()) != f.endpoints.Node {
			c.remove(k, f)
		}
	}
}

func (f *flow) size() int {
	return f.queued + f.buffered + cap(f.buf)
}

func (c *capture) remove(k flowKey, f *flow) {
	if c.bytes > maxBuffered || f.queued != 0 || len(f.streams) != 0 ||
		f.http1 != nil && f.http1.signal != "skip" ||
		f.http1 == nil && f.mode == http1 && len(f.buf) != 0 {
		c.miss()
	}
	c.bytes -= f.size()
	delete(c.flows, k)
}

// Linux SOCK_DGRAM packet sockets strip the link layer. Filter fragments
// and unsupported next headers here too. Truncated input must never reach
// an unchecked offset (including the TCP data offset).
func splitPacket(b []byte) (k flowKey, tcp []byte) {
	if len(b) < 20 {
		return
	}
	var src, dst netip.Addr
	switch b[0] >> 4 {
	case 4:
		ihl := int(b[0]&15) * 4
		n := int(binary.BigEndian.Uint16(b[2:]))
		if n == 0 { // GSO
			n = len(b)
		}
		if ihl < 20 || n < ihl+20 || n > len(b) || b[9] != 6 || binary.BigEndian.Uint16(b[6:])&0x3fff != 0 {
			return
		}
		src = netip.AddrFrom4([4]byte(b[12:16]))
		dst = netip.AddrFrom4([4]byte(b[16:20]))
		tcp = b[ihl:n]
	case 6:
		n := int(binary.BigEndian.Uint16(b[4:]))
		if n == 0 {
			n = len(b) - 40
		}
		if n < 20 || n+40 > len(b) || b[6] != 6 {
			return
		}
		src = netip.AddrFrom16([16]byte(b[8:24])).Unmap()
		dst = netip.AddrFrom16([16]byte(b[24:40])).Unmap()
		tcp = b[40 : 40+n]
	default:
		return
	}
	k.client = netip.AddrPortFrom(src, binary.BigEndian.Uint16(tcp))
	k.server = netip.AddrPortFrom(dst, binary.BigEndian.Uint16(tcp[2:]))
	return
}

const (
	maxFlows    = 4096
	maxBuffered = 128 << 20
)

func (c *capture) packet(b []byte, now time.Time) {
	k, tcp := splitPacket(b)
	if len(tcp) < 20 {
		return
	}
	node := c.scope.Sender(k.client.Addr(), k.server.Port())
	if node == "" {
		return
	}
	off := int(tcp[12]>>4) * 4
	if off < 20 || off > len(tcp) {
		return
	}
	data := tcp[off:]
	seq, flags := binary.BigEndian.Uint32(tcp[4:]), tcp[13]
	syn := flags&2 != 0
	if syn {
		seq++
	}
	f := c.flows[k]
	if f != nil && syn && f.next != seq {
		c.remove(k, f)
		f = nil
	}
	if f == nil {
		if !syn && (len(data) == 0 || flags&4 != 0) {
			return
		}
		if len(c.flows) >= maxFlows {
			c.miss()
			return
		}
		f = &flow{next: seq, parser: parser{
			endpoints: Record{Source: k.client.Addr(), Destination: k.server, Node: node},
			miss:      c.miss,
		}}
		f.emit = func(r Record) { c.forward(k, f.active, r) }
		if !syn {
			f.mode = hunt
		}
		c.flows[k] = f
	}
	f.active = now
	if len(data) != 0 {
		old := f.size()
		f.add(seq, data, now)
		c.bytes += f.size() - old
	}
	if c.bytes > maxBuffered || flags&4 != 0 || flags&1 != 0 && len(f.pending) == 0 && !before(f.next, seq+uint32(len(data))) {
		c.remove(k, f)
	}
}

// Sequence numbers wrap. Retransmissions (including overlapping segments)
// and the same segment visible on more than one interface are normal.
func before(a, b uint32) bool { return int32(a-b) < 0 }

func (f *flow) add(seq uint32, b []byte, now time.Time) {
	if !before(f.next, seq+uint32(len(b))) {
		return
	}
	if before(f.next, seq) {
		for _, s := range f.pending {
			if s.seq == seq && len(s.data) >= len(b) {
				return
			}
		}
		if len(f.pending) == 0 {
			f.gapAt = now
		}
		data := bytes.Clone(b)
		f.pending = append(f.pending, segment{seq, data})
		f.queued += cap(data)
		if f.queued > 8<<20 || len(f.pending) > 512 {
			f.skip(now)
		}
		return
	}
	f.feed(b[f.next-seq:])
	f.next = seq + uint32(len(b))
	f.drain(now)
}

func (f *flow) drain(now time.Time) {
	for len(f.pending) != 0 {
		i := slices.IndexFunc(f.pending, func(s segment) bool { return !before(f.next, s.seq) })
		if i < 0 {
			return
		}
		s := f.pending[i]
		f.pending = slices.Delete(f.pending, i, i+1)
		f.queued -= cap(s.data)
		if end := s.seq + uint32(len(s.data)); before(f.next, end) {
			f.feed(s.data[f.next-s.seq:])
			f.next = end
		}
		f.gapAt = now
	}
}

// Abandon a hole only after allowing for delayed retransmission. Keep the
// bytes beyond it: the next export might already be in the reorder queue.
func (f *flow) skip(now time.Time) {
	first := f.pending[0].seq
	for _, s := range f.pending {
		if before(s.seq, first) {
			first = s.seq
		}
	}
	f.gap()
	f.next = first
	f.drain(now)
}

func (c *capture) sweep(now time.Time) {
	for k, f := range c.flows {
		if len(f.pending) > 0 && now.Sub(f.gapAt) >= time.Second {
			old := f.size()
			f.skip(now)
			c.bytes += f.size() - old
		}
		// Skipping a gap can turn a few queued header bytes into
		// an entire body reservation, even with no more packets.
		if c.bytes > maxBuffered || now.Sub(f.active) >= 2*time.Minute {
			c.remove(k, f)
		}
	}
}
