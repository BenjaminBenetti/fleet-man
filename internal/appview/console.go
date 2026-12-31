package appview

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Follow only new output from this instance's Docker containers. The
// panel's explicit log streams can still request older and previous runs.
// A slow telemetry reader must not hold a container's log stream open.
type console struct {
	since   time.Time
	streams map[string]*consoleStream
	lines   chan *fleetgrpc.AppLogLine
	dropped atomic.Uint32
}

type consoleStream struct {
	cancel context.CancelFunc
	done   atomic.Bool
}

func newConsole() *console {
	return &console{streams: make(map[string]*consoleStream), lines: make(chan *fleetgrpc.AppLogLine, 128)}
}

func (c *console) miss() {
	// Wake the reader even if no stream produced a line. A full queue
	// already guarantees a batch that will report the accumulated loss.
	if c.dropped.Add(1) == 1 {
		select {
		case c.lines <- nil:
		default:
		}
	}
}

func (c *console) follow(ctx context.Context, wg *sync.WaitGroup, containers []container) {
	if c.since.IsZero() {
		c.since = time.Now()
	}
	next := make(map[string]bool)
	active := 0
	for _, app := range containers {
		if app.Target.Logs == nil || app.Started.IsZero() {
			continue
		}
		live, fresh := isLive(app.Node), app.Started.After(c.since)
		if !live && !(fresh && app.Node.Status == "failing") {
			continue
		}
		key := logKey(app)
		prev := c.streams[key]
		if prev != nil && !live && prev.done.Load() {
			next[key] = true // already read this run, no live stream slot
			continue
		}
		if active == MaxLogStreams {
			c.miss()
			continue
		}
		active++
		next[key] = true
		var tail uint32
		if prev != nil {
			if !prev.done.Load() {
				continue
			}
			prev.cancel()
		} else if fresh {
			// A process may log and die before we even see its start.
			// Read a bounded tail once for runs started during collection.
			tail = 128
		}
		child, cancel := context.WithCancel(ctx)
		s := &consoleStream{cancel: cancel}
		c.streams[key] = s
		node, logs := app.nodeID(), app.Target.Logs
		wg.Go(func() {
			defer s.done.Store(true)
			defer cancel()
			opened := time.Now().UnixMilli()
			err := logs(child, tail, live, func(line *fleetgrpc.AppLogLine) {
				if child.Err() != nil || line.Previous {
					return
				}
				line.Node = node
				select {
				case c.lines <- line:
				default:
					c.miss()
				}
				// A full tail of startup lines may have left out older
				// output. Do not count subsequent live output toward it.
				if tail > 0 && line.Time < opened {
					tail--
					if tail == 0 {
						c.miss()
					}
				}
			})
			if err != nil && child.Err() == nil {
				c.miss()
			}
		})
	}
	for key, s := range c.streams {
		if !next[key] {
			s.cancel()
			delete(c.streams, key)
		}
	}
}

// ID zero distinguishes background output from interactive log streams.
func (c *console) batch(first *fleetgrpc.AppLogLine) Event {
	b := &fleetgrpc.ApplicationLogsReply{}
	for size, l := 0, first; ; {
		if l != nil {
			b.Lines = append(b.Lines, l)
			size += len(l.Text)
		}
		if size >= 32<<10 || len(b.Lines) >= 64 {
			break
		}
		select {
		case l = <-c.lines:
			continue
		default:
		}
		break
	}
	b.Dropped = c.dropped.Swap(0)
	return Event{Logs: b}
}

// ConsoleLine runs in fleetd. Recheck the helper's values before adding
// them to the shared searchable history. Derive ids only from masked text.
func ConsoleLine(line *fleetgrpc.AppLogLine) *fleetgrpc.AppLogLine {
	if line == nil || line.Previous || line.Time <= 0 || len(line.Text) > maxLogChars*4 {
		return nil
	}
	switch line.Level {
	case "debug", "info", "warn", "error":
	default:
		return nil
	}
	text := maskDetails(maskText(line.Text))
	return &fleetgrpc.AppLogLine{Time: line.Time, Node: line.Node, Level: line.Level,
		Text: text, Cut: line.Cut, TraceId: logTraceID(text)}
}
