package tap

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func examplePacket(ip netip.Addr, port uint16, seq uint32, flags byte, data []byte) []byte {
	var b []byte
	if ip.Is4() {
		b = make([]byte, 20)
		b[0], b[9] = 0x45, 6
		copy(b[12:], ip.AsSlice())
		copy(b[16:], []byte{10, 0, 0, 3})
	} else {
		b = make([]byte, 40)
		b[0], b[6] = 0x60, 6
		copy(b[8:], ip.AsSlice())
		b[39] = 1
	}
	tcp := make([]byte, 20)
	binary.BigEndian.PutUint16(tcp, 12345)
	binary.BigEndian.PutUint16(tcp[2:], port)
	binary.BigEndian.PutUint32(tcp[4:], seq)
	tcp[12], tcp[13] = 0x50, flags
	return append(append(b, tcp...), data...)
}

func frame(kind, flags byte, id uint32, data []byte) []byte {
	b := make([]byte, 9)
	binary.BigEndian.PutUint32(b, uint32(len(data))<<8)
	b[3], b[4] = kind, flags
	binary.BigEndian.PutUint32(b[5:], id)
	return append(b, data...)
}

func rpc(id uint32, s string) []byte {
	return append(frame(1, 4, id, []byte("h")), frame(0, 1, id, append(binary.BigEndian.AppendUint32([]byte{0}, uint32(len(s))), s...))...)
}

const post = "POST /v1/traces HTTP/1.1\r\nContent-Length: 3\r\nAuthorization: Bearer SECRET\r\n\r\none"

func TestStream(t *testing.T) {
	chunked := "POST /v1/logs HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n1;ext\r\nt\r\n2\r\nwo\r\n0\r\nTrailer: value\r\n\r\n"
	multi := bytes.Join([][]byte{
		[]byte(preface), frame(4, 0, 0, nil), frame(1, 4, 1, []byte("a")), frame(1, 4, 3, []byte("b")),
		frame(0, 0, 1, []byte{0, 0, 0}), frame(0, 9, 3, []byte{1, 1, 0, 0, 0, 3, 't', 'w', 'o', 0}), frame(0, 1, 1, []byte{0, 3, 'o', 'n', 'e'}),
	}, nil)
	for _, tc := range []struct {
		name string
		data []byte
		want []string
	}{
		{"chunked", []byte(post + chunked + post), []string{"one", "two", "one"}},
		{"h2 interleaved", multi, []string{"two", "one"}},
		{"h2 midstream", append([]byte("garbage ... "), rpc(33, "ok")...), []string{"ok"}},
		{"http midstream", []byte("body from before" + post), []string{"one"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, step := range []int{1, 7, len(tc.data)} {
				var got []string
				p := parser{emit: func(r Record) { got = append(got, string(r.Body)) }, miss: func() { t.Error("unexpected loss") }}
				for b := tc.data; len(b) > 0; {
					n := min(step, len(b))
					p.feed(b[:n])
					b = b[n:]
				}
				if !slices.Equal(got, tc.want) || p.buffered != 0 {
					t.Fatalf("step %d got %v buffered %d", step, got, p.buffered)
				}
			}
		})
	}
}

func TestReassembly(t *testing.T) {
	for _, protocol := range []string{"gRPC", "HTTP"} {
		t.Run(protocol, func(t *testing.T) {
			start := uint32(0xfffffff1)
			ip := netip.MustParseAddr("fd00::2")
			var got []Record
			gaps := 0
			c := capture{emit: func(r Record) { got = append(got, r) }, miss: func() { gaps++ }}
			c.configure(Scope{Sources: map[netip.Addr]string{ip: "api"}, Ports: []uint16{5317}})
			now := time.Now()
			put := func(off int, b []byte) { c.packet(examplePacket(ip, 5317, start+uint32(off), 0, b), now) }
			a, b := []byte(preface+string(rpc(1, "one"))), rpc(3, "two")
			if protocol == "HTTP" {
				a, b = []byte(post), []byte(post)
			}
			c.packet(examplePacket(ip, 5317, start-1, 2, nil), now)
			put(0, a[:10])
			put(20, a[20:])
			put(20, a[20:])
			put(7, a[7:25])
			put(0, a)
			if len(got) != 1 || string(got[0].Body) != "one" || gaps != 0 {
				t.Fatalf("retransmit: %v gaps %d", got, gaps)
			}
			put(len(a), b[:8])
			rest := append([]byte("undecodable tail"), b...)
			put(len(a)+32, rest[:18])
			put(len(a)+50, rest[18:])
			c.sweep(now.Add(2 * time.Second))
			if len(got) != 2 || !bytes.Equal(got[1].Body, b[len(b)-3:]) || gaps != 1 || c.bytes != 0 {
				t.Fatalf("recovery: %v gaps %d bytes %d", got, gaps, c.bytes)
			}
			c.configure(Scope{Sources: map[netip.Addr]string{ip: "other"}, Ports: []uint16{5317}})
			if len(c.flows) != 0 {
				t.Error("old connection survived reassignment")
			}
			c.packet(examplePacket(netip.MustParseAddr("fd00::3"), 5317, 0, 0, a), now)
			c.packet(examplePacket(ip, 4317, 0, 0, a), now)
			if len(got) != 2 {
				t.Fatal("out of scope data")
			}
		})
	}
}

func TestEncrypted(t *testing.T) {
	var got []Record
	p := parser{emit: func(r Record) { got = append(got, r) }, miss: func() { t.Error("missed") }}
	p.feed([]byte{0x16, 3})
	p.feed([]byte{1, 1, 2})
	p.feed([]byte(post))
	if len(got) != 1 || !got[0].TLS || len(got[0].Body) != 0 {
		t.Fatalf("encrypted traffic decoded: %v", got)
	}
}

func FuzzParser(f *testing.F) {
	f.Add([]byte(post))
	f.Add([]byte("POST / HTTP/1.1\r\nContent-Length: -1\r\n\r\n"))
	f.Add(append([]byte(preface), frame(0, 9, 1, []byte{42})...))
	f.Fuzz(func(t *testing.T, data []byte) {
		splitPacket(data)
		p := parser{emit: func(Record) {}, miss: func() {}}
		p.feed(data)
		p.gap()
		p.feed(data)
	})
}

func TestMultiplexedLargeBodies(t *testing.T) {
	// Together these exceed two maximum-sized messages. An individual
	// unary request still has the usual body limit.
	const streams, size, chunk = 9, 4 << 20, 512 << 10
	received := 0
	p := parser{emit: func(r Record) {
		if len(r.Body) != size || r.Body[0] != 42 || r.Body[size-1] != 42 {
			t.Fatal("truncated export")
		}
		received++
	}, miss: func() { t.Fatal("dropped interleaved requests") }}
	p.feed([]byte(preface))
	for i := range streams {
		id := uint32(2*i + 1)
		p.feed(frame(1, 4, id, []byte("h")))
		p.feed(frame(0, 0, id, binary.BigEndian.AppendUint32([]byte{0}, size)))
	}
	if p.buffered != streams*(size+5) {
		t.Fatal("body reservations not charged")
	}
	data := bytes.Repeat([]byte{42}, chunk)
	for part := range size / chunk {
		var flags byte
		if part == size/chunk-1 {
			flags = 1
		}
		for i := range streams {
			b := frame(0, flags, uint32(2*i+1), data)
			p.feed(b)
			clear(b) // packet memory can be reused immediately
		}
	}
	if received != streams || p.buffered != 0 {
		t.Fatalf("received %d, buffered %d", received, p.buffered)
	}
}

func TestBorrowedInput(t *testing.T) {
	var got []Record
	p := parser{emit: func(r Record) { got = append(got, r) }, miss: func() { t.Fatal("unexpected gap") }}
	b := []byte(post + post[:17])
	p.feed(b)
	clear(b)
	p.feed([]byte(post[17:]))
	if len(got) != 2 || string(got[0].Body) != "one" || string(got[1].Body) != "one" {
		t.Fatal("retained packet buffer")
	}
}

func TestChunkReleasesAssemblyBuffer(t *testing.T) {
	var received int
	p := parser{emit: func(r Record) { received += len(r.Body) }, miss: func() { t.Fatal("unexpected gap") }}
	p.feed([]byte("POST /v1/traces HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n100000\r\n"))
	p.feed(bytes.Repeat([]byte{'a'}, 1<<20))
	p.feed([]byte("\r\n0\r\n\r\nPOST "))
	if received != 1<<20 || p.buffered != 0 || string(p.buf) != "POST " || cap(p.buf) > 32 {
		t.Fatalf("received %d, left %d + %d", received, p.buffered, cap(p.buf))
	}
}

func TestSkipUnrelatedHTTP(t *testing.T) {
	ordinary := "POST /login HTTP/1.1\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 6\r\n\r\nSECRET"
	jsonPost := "POST /orders HTTP/1.1\r\nContent-Type: application/json; charset=utf-8\r\nContent-Length: 8\r\n\r\n\"SECRET\""
	chunked := "POST /v1/metrics HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n6\r\nSECRET\r\n0\r\n\r\n"
	var got []string
	p := parser{emit: func(r Record) { got = append(got, string(r.Body)) }, miss: func() { t.Error("unexpected loss") }}
	for _, b := range []byte(ordinary + chunked + jsonPost + post) {
		p.feed([]byte{b})
	}
	if !slices.Equal(got, []string{"one"}) {
		t.Fatalf("forwarded unrelated traffic: %v", got)
	}
}

func TestSuppressPublishedPortCopy(t *testing.T) {
	source := netip.MustParseAddr("10.0.0.2")
	var got []string
	c := capture{emit: func(r Record) { got = append(got, string(r.Body)) }, miss: func() { t.Error("unexpected loss") }}
	c.configure(Scope{Host: true, Sources: map[netip.Addr]string{source: "api"}, Ports: []uint16{34317, 4317}})
	now := time.Now()
	for _, port := range []uint16{34317, 4317} {
		c.packet(examplePacket(source, port, 0, 2, nil), now)
		c.packet(examplePacket(source, port, 1, 0, []byte(post+post)), now)
	}
	if !slices.Equal(got, []string{"one", "one"}) {
		t.Fatal("should keep both original requests but not their copies", got)
	}
}

func TestReassemblyGapRespectsGlobalBudget(t *testing.T) {
	ip := netip.MustParseAddr("10.0.0.2")
	misses := 0
	c := capture{emit: func(Record) { t.Fatal("incomplete body exported") }, miss: func() { misses++ }}
	c.configure(Scope{Sources: map[netip.Addr]string{ip: "api"}, Ports: []uint16{4318}})
	now := time.Now()
	// A gap just before the next HTTP request defers its body reservation
	// until the periodic sweep. No further packet need arrive.
	header := []byte("POST /v1/logs HTTP/1.1\r\nContent-Length: 16777216\r\n\r\n")
	for i := range maxBuffered/MaxBody + 2 {
		for _, p := range [][]byte{examplePacket(ip, 4318, 1, 2, nil), examplePacket(ip, 4318, 100, 0, header)} {
			binary.BigEndian.PutUint16(p[20:], uint16(2000+i))
			c.packet(p, now)
		}
	}
	c.sweep(now.Add(time.Second))
	if c.bytes > maxBuffered || misses == 0 {
		t.Fatalf("retained %d bytes after %d gaps, limit %d", c.bytes, misses, maxBuffered)
	}
	c.sweep(now.Add(3 * time.Minute))
	if len(c.flows) != 0 || c.bytes != 0 {
		t.Fatalf("leaked %d bytes and %d flows", c.bytes, len(c.flows))
	}
}

func TestInterruptedExport(t *testing.T) {
	ip := netip.MustParseAddr("10.0.0.2")
	for _, end := range []string{"FIN", "RST", "expiry", "scope"} {
		t.Run(end, func(t *testing.T) {
			misses := 0
			c := capture{emit: func(Record) { t.Fatal("exported incomplete body") }, miss: func() { misses++ }}
			c.configure(Scope{Sources: map[netip.Addr]string{ip: "api"}, Ports: []uint16{4318}})
			now := time.Now()
			c.packet(examplePacket(ip, 4318, 0, 2, nil), now)
			c.packet(examplePacket(ip, 4318, 1, 0, []byte(post[:len(post)-1])), now)
			switch end {
			case "FIN":
				c.packet(examplePacket(ip, 4318, uint32(len(post)), 1, nil), now)
			case "RST":
				c.packet(examplePacket(ip, 4318, uint32(len(post)), 4, nil), now)
			case "expiry":
				c.sweep(now.Add(3 * time.Minute))
			case "scope":
				c.configure(Scope{})
			}
			if misses != 1 || len(c.flows) != 0 || c.bytes != 0 {
				t.Errorf("misses %d, flows %d, bytes %d", misses, len(c.flows), c.bytes)
			}
		})
	}
}

func TestHTTP2BodyLimits(t *testing.T) {
	var sizes []int
	gaps := 0
	p := parser{emit: func(r Record) { sizes = append(sizes, len(r.Body)) }, miss: func() { gaps++ }}
	p.feed([]byte(preface))
	// A peer may negotiate DATA frames larger than a MiB.
	p.feed(frame(1, 4, 1, []byte("h")))
	p.feed(frame(0, 1, 1, bytes.Repeat([]byte{'a'}, 2<<20)))
	if gaps != 0 || !slices.Equal(sizes, []int{2 << 20}) {
		t.Errorf("lost negotiated frame: sizes %v gaps %d", sizes, gaps)
	}
	// Only a framed gRPC export can use five extra bytes. An oversize
	// h2c body must not reach Write, which would end the entire tap.
	p.feed(frame(1, 4, 3, []byte("h")))
	chunk := frame(0, 0, 3, bytes.Repeat([]byte{'a'}, 512<<10))
	for range MaxBody / (512 << 10) {
		p.feed(chunk)
	}
	p.feed(frame(0, 1, 3, []byte{'a'}))
	p.feed(rpc(5, "ok"))
	if gaps != 1 || !slices.Equal(sizes, []int{2 << 20, 2}) || p.buffered != 0 {
		t.Errorf("oversize h2c export or failed recovery: sizes %v gaps %d bytes %d", sizes, gaps, p.buffered)
	}
}

func TestHTTP2ResetReportsPartialExport(t *testing.T) {
	gaps := 0
	p := parser{emit: func(r Record) { t.Fatal("reset request exported") }, miss: func() { gaps++ }}
	p.feed([]byte(preface))
	p.feed(frame(1, 4, 1, []byte("h")))
	p.feed(frame(0, 0, 1, []byte{0, 0, 0, 0, 5, 7}))
	p.feed(frame(3, 0, 1, []byte{0, 0, 0, 8}))
	if p.buffered != 0 || len(p.streams) != 0 || gaps != 1 {
		t.Fatalf("reset left %d bytes, %d streams, %d gaps", p.buffered, len(p.streams), gaps)
	}
}
