package tap

import (
	"context"
	"encoding/binary"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// Reject at the socket, before a packet is copied into our ring. Restrict
// both ports and sources, even when in a joined network namespace.
func filter(s Scope) ([]bpf.Instruction, error) {
	if len(s.Ports) == 0 || len(s.Ports) > 128 || len(s.Sources) == 0 || len(s.Sources) > 2048 {
		return nil, errors.New("invalid capture scope")
	}
	drop := bpf.RetConstant{Val: 0}
	accept := bpf.RetConstant{Val: 1 << 18}
	version := func(ipv4 bool) []bpf.Instruction {
		var code []bpf.Instruction
		if ipv4 {
			code = append(code,
				bpf.LoadAbsolute{Off: 9, Size: 1},
				bpf.JumpIf{Cond: bpf.JumpEqual, Val: 6, SkipTrue: 1}, drop,
				bpf.LoadAbsolute{Off: 6, Size: 2},
				bpf.JumpIf{Cond: bpf.JumpBitsSet, Val: 0x3fff, SkipFalse: 1}, drop,
				bpf.LoadMemShift{Off: 0}, bpf.LoadIndirect{Off: 2, Size: 2})
		} else {
			code = append(code,
				bpf.JumpIf{Cond: bpf.JumpEqual, Val: 6, SkipTrue: 1}, drop,
				bpf.LoadAbsolute{Off: 6, Size: 1},
				bpf.JumpIf{Cond: bpf.JumpEqual, Val: 6, SkipTrue: 1}, drop,
				bpf.LoadAbsolute{Off: 42, Size: 2})
		}
		for i, port := range s.Ports {
			code = append(code, bpf.JumpIf{Cond: bpf.JumpEqual, Val: uint32(port), SkipTrue: uint8(len(s.Ports) - i)})
		}
		code = append(code, drop)
		if ipv4 {
			code = append(code, bpf.LoadAbsolute{Off: 12, Size: 4})
		}
		for _, ip := range slices.SortedFunc(maps.Keys(s.Sources), netip.Addr.Compare) {
			if !ip.IsValid() || ip.Is4() != ipv4 {
				continue
			}
			if ipv4 {
				code = append(code, bpf.JumpIf{Cond: bpf.JumpEqual, Val: binary.BigEndian.Uint32(ip.AsSlice()), SkipFalse: 1})
			} else {
				for i := range 4 {
					word := binary.BigEndian.Uint32(ip.AsSlice()[4*i:])
					code = append(code, bpf.LoadAbsolute{Off: uint32(8 + 4*i), Size: 4},
						bpf.JumpIf{Cond: bpf.JumpEqual, Val: word, SkipFalse: uint8(7 - 2*i)})
				}
			}
			code = append(code, accept)
		}
		return append(code, drop)
	}
	v4 := version(true)
	program := []bpf.Instruction{
		bpf.LoadAbsolute{Off: 0, Size: 1},
		bpf.ALUOpConstant{Op: bpf.ALUOpShiftRight, Val: 4},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: 4, SkipTrue: 1},
		bpf.Jump{Skip: uint32(len(v4))},
	}
	program = append(program, v4...)
	program = append(program, version(false)...)
	if len(program) > 4096 {
		return nil, errors.New("capture filter too large")
	}
	return program, nil
}

type ring struct {
	fd            int
	data          []byte
	index, blocks int
	active        bool
}

func (r *ring) setScope(s Scope) error {
	code, err := filter(s)
	if err != nil {
		return err
	}
	raw, err := bpf.Assemble(code)
	if err != nil {
		return err
	}
	fs := make([]unix.SockFilter, len(raw))
	for i, inst := range raw {
		fs[i] = unix.SockFilter{Code: inst.Op, Jt: inst.Jt, Jf: inst.Jf, K: inst.K}
	}
	return unix.SetsockoptSockFprog(r.fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &unix.SockFprog{Len: uint16(len(fs)), Filter: &fs[0]})
}

func (r *ring) close() {
	if r.data != nil {
		_ = unix.Munmap(r.data)
	}
	_ = unix.Close(r.fd)
}

const (
	blockSize    = 1 << 20
	normalBlocks = 64
)

// A packet ring reserves all its pages at creation, even if the instance
// never exports anything. Keep watching the default ports with a smaller
// ring until discovery finds an exporter or a receiver.
func initialBlocks(s Scope) int {
	if s.Probing {
		return 16
	}
	return normalBlocks
}

func openRing(s Scope, blocks int) (*ring, error) {
	// Protocol zero receives nothing until the scope and ring are in place.
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	r := &ring{fd: fd, blocks: blocks}
	if err = r.setScope(s); err == nil {
		err = unix.SetsockoptInt(fd, unix.SOL_PACKET, unix.PACKET_VERSION, unix.TPACKET_V3)
	}
	if err == nil {
		err = unix.SetsockoptTpacketReq3(fd, unix.SOL_PACKET, unix.PACKET_RX_RING, &unix.TpacketReq3{
			Block_size: blockSize, Block_nr: uint32(blocks), Frame_size: 2048,
			Frame_nr: uint32(blocks) * blockSize / 2048, Retire_blk_tov: 30,
		})
	}
	if err == nil {
		r.data, err = unix.Mmap(fd, 0, blockSize*blocks, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	}
	if err == nil {
		var protocol [2]byte
		binary.BigEndian.PutUint16(protocol[:], unix.ETH_P_ALL)
		err = unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: binary.NativeEndian.Uint16(protocol[:])})
	}
	if err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

// Consume a single TPACKET_V3 block. The status word at offset eight
// transfers ownership between kernel and reader. No slice into the block
// may survive the store back to TP_STATUS_KERNEL.
func (r *ring) step(c *capture, now time.Time) error {
	b := r.data[r.index*blockSize : (r.index+1)*blockSize]
	status := (*uint32)(unsafe.Pointer(&b[8]))
	if atomic.LoadUint32(status)&unix.TP_STATUS_USER == 0 {
		_, err := unix.Poll([]unix.PollFd{{Fd: int32(r.fd), Events: unix.POLLIN}}, 100)
		if err != unix.EINTR {
			return err
		}
		return nil
	}
	n := binary.NativeEndian.Uint32(b[12:])
	off := binary.NativeEndian.Uint32(b[16:])
	for ; n > 0; n-- {
		h := (*unix.Tpacket3Hdr)(unsafe.Pointer(&b[off]))
		start := off + uint32(h.Net)
		c.packet(b[start:start+h.Snaplen], now)
		off += h.Next_offset
	}
	atomic.StoreUint32(status, unix.TP_STATUS_KERNEL)
	r.index = (r.index + 1) % r.blocks
	return nil
}

// Reading PACKET_STATISTICS resets the counters. Remember whether the
// ring has ever received packets, including a block still in the kernel.
func (r *ring) drops() bool {
	stats, err := unix.GetsockoptTpacketStatsV3(r.fd, unix.SOL_PACKET, unix.PACKET_STATISTICS)
	r.active = r.active || err != nil || stats.Packets != 0
	return err == nil && stats.Drops != 0
}

func (r *ring) targetBlocks(s Scope, dropped bool) int {
	if dropped {
		return min(256, max(normalBlocks, 2*r.blocks))
	}
	if r.active {
		return r.blocks
	}
	return max(r.blocks, initialBlocks(s))
}

func (r *ring) grow(c *capture, dropped bool) *ring {
	blocks := r.targetBlocks(c.scope, dropped)
	if blocks == r.blocks {
		return r
	}
	next, err := openRing(c.scope, blocks)
	if err != nil {
		return r
	}
	// A newly discovered exporter can upgrade an unused ring, but never
	// discard a live stream for that upgrade. Check the old ring after
	// the new socket is listening, so the two overlap.
	if !dropped {
		if r.drops() {
			c.miss()
		} else if r.active {
			next.close()
			return r
		}
	}
	r.close()
	return next
}

func sniff(ctx context.Context, c *capture, changes <-chan Scope, ready func()) error {
	r, err := openRing(c.scope, initialBlocks(c.scope))
	if err != nil {
		return err
	}
	defer func() { r.close() }()
	ready()
	check := time.Now()
	for ctx.Err() == nil {
		select {
		case s := <-changes:
			if err := r.setScope(s); err != nil {
				return err
			}
			c.configure(s)
			r = r.grow(c, false)
		default:
		}
		now := time.Now()
		if err := r.step(c, now); err != nil {
			return err
		}
		if now.Sub(check) < time.Second {
			continue
		}
		check = now
		c.sweep(now)
		if r.drops() {
			c.miss()
			r = r.grow(c, true)
		}
	}
	return nil
}
