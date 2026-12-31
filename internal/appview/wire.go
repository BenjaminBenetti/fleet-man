package appview

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime/debug"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	"github.com/BenjaminBenetti/fleet-man/internal/version"
)

const (
	Protocol   = 2
	Lease      = tap.Lease
	maxLine    = 160 << 10
	MaxHistory = 4 << 20

	// Two panels can each follow every service in a 60-container map.
	// Keep capacity for controls even if all log slots are occupied.
	MaxLogStreams = 128
	MaxRequests   = MaxLogStreams + 8
)

type Command struct {
	Op          string          `json:"op"` // open, ping, ack, contexts, action, logs, forward, cancel
	Ack         uint64          `json:"ack,omitempty"`
	ID          uint64          `json:"id,omitempty"`
	Config      *Config         `json:"config,omitempty"`
	History     json.RawMessage `json:"history,omitempty"`
	Contexts    []string        `json:"contexts,omitempty"`
	Collect     bool            `json:"collect,omitempty"`
	Target      string          `json:"target,omitempty"`
	Action      string          `json:"action,omitempty"`
	ActionToken string          `json:"action_token,omitempty"`
	Port        uint32          `json:"port,omitempty"`
	Peer        string          `json:"peer,omitempty"` // daemon-verified Compose sibling, never an RPC argument
	Tail        uint32          `json:"tail,omitempty"`
	Follow      bool            `json:"follow,omitempty"`
}

type Event struct {
	Routes  []Route                            `json:"routes,omitzero"`
	Export  *tap.Record                        `json:"-"`
	Ready   int                                `json:"ready,omitempty"`
	Build   string                             `json:"build,omitempty"`
	Pong    bool                               `json:"pong,omitempty"`
	Frame   *fleetgrpc.ApplicationFrame        `json:"frame,omitempty"`
	History json.RawMessage                    `json:"history,omitempty"`
	ID      uint64                             `json:"id,omitempty"`
	Logs    *fleetgrpc.ApplicationLogsReply    `json:"logs,omitempty"`
	Forward *fleetgrpc.ApplicationForwardReply `json:"forward,omitempty"`
	Done    bool                               `json:"done,omitempty"`
	Error   string                             `json:"error,omitempty"`
}

// HelperBuild distinguishes releases that speak the same protocol but
// disagree about which containers belong to an instance. In development
// the full and pod binaries share the module's VCS version when available.
func HelperBuild() string {
	if version.Version != "" {
		return version.Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

// A large history is transferred a piece at a time. Keep even these
// infrequent messages under the same limit as map frames and log batches.
type chunk struct {
	Data []byte `json:"chunk"`
	More bool   `json:"more"`
}

func Write(w io.Writer, value any) error {
	if e, ok := value.(Event); ok && e.Export != nil {
		return tap.Write(w, e.Export)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) < maxLine {
		_, err = w.Write(append(data, '\n'))
		return err
	}
	if len(data) > MaxHistory+maxLine {
		return errors.New("application history too large")
	}
	enc := json.NewEncoder(w)
	for len(data) != 0 {
		n := min(len(data), frameBudget)
		if err := enc.Encode(chunk{data[:n], n < len(data)}); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

type Reader struct{ r *bufio.Reader }

func NewReader(r io.Reader) *Reader {
	return &Reader{bufio.NewReaderSize(r, maxLine)}
}

func (r *Reader) Read(value any) error {
	// The high byte of a capture record's header length is always zero.
	// Ordinary helper messages remain JSON lines in both directions.
	if b, _ := r.r.Peek(1); len(b) == 1 && b[0] == 0 {
		e, ok := value.(*Event)
		if !ok {
			return errors.New("unexpected capture record")
		}
		var err error
		e.Export, err = tap.Read(r.r)
		return err
	}
	var data []byte
	for {
		b, err := r.r.ReadSlice('\n')
		// As with the original line scanner, accept a complete final
		// JSON value even if the pipe closes without a trailing newline.
		if err != nil && !(err == io.EOF && len(b) > 0) {
			return err
		}
		if len(data) == 0 && !bytes.HasPrefix(b, []byte(`{"chunk":`)) {
			return json.Unmarshal(b, value)
		}
		var c chunk
		if json.Unmarshal(b, &c) != nil || len(c.Data) == 0 || len(c.Data)+len(data) > MaxHistory+maxLine {
			return errors.New("invalid application message")
		}
		data = append(data, c.Data...)
		if !c.More {
			return json.Unmarshal(data, value)
		}
	}
}

// RunHelper owns the streams. Closing either end, losing the daemon's
// heartbeats or failing a write stops all sources and follows, including
// when an exec transport keeps the remote command alive after hanging up.
func RunHelper(ctx context.Context, input io.ReadCloser, output io.WriteCloser) error {
	return serveHelper(ctx, input, output, Lease)
}

func serveHelper(parent context.Context, input io.ReadCloser, output io.WriteCloser, lease time.Duration) error {
	ctx, cancel := context.WithCancel(parent)
	window := tap.NewWindow(ctx, output)
	// While observe is writing a large export it can be waiting for an
	// ack behind a burst of requests. Hold each request and its cancel,
	// with room for configuration and heartbeats. Never block the only
	// reader of acknowledgements on the writer that needs them.
	commands := make(chan Command, 2*MaxRequests+8)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	wg.Go(func() {
		<-ctx.Done()
		input.Close()
		output.Close()
	})
	wg.Go(func() {
		defer cancel()
		timer := time.AfterFunc(lease, cancel)
		defer timer.Stop()
		reader := NewReader(input)
		for ctx.Err() == nil {
			var cmd Command
			if err := reader.Read(&cmd); err != nil {
				return
			}
			if cmd.Op == "ack" {
				window.Ack(cmd.Ack)
				continue
			}
			if cmd.Op == "ping" {
				timer.Reset(lease)
			}
			select {
			case commands <- cmd:
			case <-ctx.Done():
				return
			default:
				return // overloaded peer: reconnect rather than deadlock
			}
		}
	})
	send := func(e Event) error {
		if err := Write(window, e); err != nil {
			cancel()
			return errors.New("application stream closed")
		}
		return nil
	}
	if err := send(Event{Ready: Protocol, Build: HelperBuild()}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case open := <-commands:
		if open.Op != "open" || open.Config == nil {
			return errors.New("expected application configuration")
		}
		cfg := *open.Config
		cfg.Host = false
		if cfg.Socket == "" {
			cfg.Workspace = workspaceDir()
		}
		return observe(ctx, cfg, open.History, open.Contexts, commands, send)
	}
}
