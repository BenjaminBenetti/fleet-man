package tap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

const Lease = 15 * time.Second

const ReceiverHeartbeat = 150 * time.Millisecond

// Control travels down stdin. A stand-in first probes its name before
// the parent assigns the alias. Only a ping renews the lease.
type Control struct {
	Probe    string     `json:",omitempty"`
	Resolver netip.Addr `json:",omitzero"`
	Scope    *Scope     `json:",omitempty"`
	Alias    string     `json:",omitempty"`
	Ack      uint64     `json:",omitempty"`
	Ping     bool       `json:",omitempty"`
	Withdraw bool       `json:",omitempty"`
	Detached bool       `json:",omitempty"`
	Drain    *Drain     `json:",omitempty"`
}

// Queue bounds both the record count and bytes queued for a slower pipe.
// Keep reading the ring even if the viewer, network or daemon falls behind.
type Queue struct {
	Records chan Record
	size    atomic.Int64
	missed  atomic.Bool
}

func NewQueue() *Queue { return &Queue{Records: make(chan Record, 1024)} }

func (q *Queue) Push(r Record) {
	if q.size.Add(int64(cap(r.Body))) <= 64<<20 {
		select {
		case q.Records <- r:
			return
		default:
		}
	}
	q.Done(r)
	q.missed.Store(true)
}

func (q *Queue) Done(r Record) { q.size.Add(-int64(cap(r.Body))) }
func (q *Queue) Lost() bool    { return q.missed.Swap(false) }

// Run owns stdin/stdout inside a disposable helper container. Either EOF,
// expiry or a write failure stops the packet socket or the stand-in.
func Run(parent context.Context, input io.ReadCloser, output io.WriteCloser) error {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		_ = input.Close()
		_ = output.Close()
		wg.Wait()
	}()
	timer := time.AfterFunc(Lease, cancel)
	defer timer.Stop()
	w := NewWindow(ctx, output)
	open := make(chan Control, 1)
	changes := make(chan Scope, 1)
	withdraw := make(chan struct{}, 1)
	detached := make(chan struct{}, 1)
	drain := make(chan *Drain, 1)
	wg.Go(func() {
		defer cancel()
		in := bufio.NewScanner(input)
		in.Buffer(nil, 1<<20)
		first := true
		var probed string
		var resolver netip.Addr
		for in.Scan() {
			var cmd Control
			if json.Unmarshal(in.Bytes(), &cmd) != nil {
				return
			}
			if first {
				if cmd.Probe != "" && probed == "" {
					probed = cmd.Probe
					resolver = cmd.Resolver
					missing := aliasMissing(ctx, probed, resolver)
					if Write(w, &Record{Ready: missing}) != nil || !missing {
						return
					}
					continue
				}
				if cmd.Scope == nil || cmd.Alias != probed {
					return
				}
				cmd.Resolver = resolver
				open <- cmd
				first = false
				continue
			}
			if cmd.Ping {
				timer.Reset(Lease)
			}
			if cmd.Ack > 0 {
				w.Ack(cmd.Ack)
			}
			if cmd.Withdraw {
				select {
				case withdraw <- struct{}{}:
				default:
				}
			}
			if cmd.Detached {
				select {
				case detached <- struct{}{}:
				default:
					return
				}
			}
			if cmd.Drain != nil {
				select {
				case drain <- cmd.Drain:
				default:
					return
				}
			}
			if cmd.Scope != nil {
				select {
				case <-changes:
				default:
				}
				changes <- *cmd.Scope
			}
		}
	})
	var config Control
	select {
	case <-ctx.Done():
		return nil
	case config = <-open:
	}
	q := NewQueue()
	wg.Go(func() {
		defer cancel()
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case r := <-q.Records:
				r.Missed = r.Missed || q.Lost()
				err := Write(w, &r)
				q.Done(r)
				if err != nil {
					return
				}
			}
		}
	})
	if config.Alias != "" || config.Drain != nil {
		wg.Go(func() {
			tick := time.NewTicker(ReceiverHeartbeat)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					q.Push(Record{Alive: true})
				}
			}
		})
		r := receiver{emit: q.Push, changes: changes, withdraw: withdraw, detached: detached, drain: drain}
		if config.Drain != nil {
			return r.forward(ctx, config.Drain, *config.Scope, nil)
		}
		return r.standIn(ctx, config.Alias, config.Resolver, *config.Scope)
	}
	if len(config.Scope.Sources) == 0 {
		return errors.New("empty sender list")
	}
	c := capture{emit: q.Push, miss: func() { q.Push(Record{Missed: true}) }}
	c.configure(*config.Scope)
	return sniff(ctx, &c, changes, func() { q.Push(Record{Ready: true}) })
}
