package appview

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

const (
	Protocol   = 1
	Lease      = 15 * time.Second
	maxLine    = 160 << 10
	MaxHistory = 4 << 20

	// Two panels can each follow every service in a 60-container map.
	// Keep capacity for controls even if all log slots are occupied.
	MaxLogStreams = 128
	MaxRequests   = MaxLogStreams + 8
)

type Command struct {
	Op          string          `json:"op"` // open, ping, contexts, action, logs, forward, cancel
	ID          uint64          `json:"id,omitempty"`
	Config      *Config         `json:"config,omitempty"`
	History     json.RawMessage `json:"history,omitempty"`
	Contexts    []string        `json:"contexts,omitempty"`
	Target      string          `json:"target,omitempty"`
	Action      string          `json:"action,omitempty"`
	ActionToken string          `json:"action_token,omitempty"`
	Port        uint32          `json:"port,omitempty"`
	Peer        string          `json:"peer,omitempty"` // daemon-verified Compose sibling, never an RPC argument
	Tail        uint32          `json:"tail,omitempty"`
	Follow      bool            `json:"follow,omitempty"`
}

type Event struct {
	Ready   int                                `json:"ready,omitempty"`
	Pong    bool                               `json:"pong,omitempty"`
	Frame   *fleetgrpc.ApplicationFrame        `json:"frame,omitempty"`
	History json.RawMessage                    `json:"history,omitempty"`
	ID      uint64                             `json:"id,omitempty"`
	Logs    *fleetgrpc.ApplicationLogsReply    `json:"logs,omitempty"`
	Forward *fleetgrpc.ApplicationForwardReply `json:"forward,omitempty"`
	Done    bool                               `json:"done,omitempty"`
	Error   string                             `json:"error,omitempty"`
}

// A large history is transferred a piece at a time. Keep even these
// infrequent messages under the same limit as map frames and log batches.
type chunk struct {
	Data []byte `json:"chunk"`
	More bool   `json:"more"`
}

func Write(w io.Writer, value any) error {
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

type Reader struct{ scanner *bufio.Scanner }

func NewReader(r io.Reader) *Reader {
	s := bufio.NewScanner(r)
	s.Buffer(nil, maxLine)
	return &Reader{s}
}

func (r *Reader) Read(value any) error {
	var data []byte
	for r.scanner.Scan() {
		b := r.scanner.Bytes()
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
	if err := r.scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}

// RunHelper owns the streams. Closing either end, losing the daemon's
// heartbeats or failing a write stops all sources and follows, including
// when an exec transport keeps the remote command alive after hanging up.
func RunHelper(ctx context.Context, input io.ReadCloser, output io.WriteCloser) error {
	return serveHelper(ctx, input, output, Lease)
}

func serveHelper(parent context.Context, input io.ReadCloser, output io.WriteCloser, lease time.Duration) error {
	ctx, cancel := context.WithCancel(parent)
	commands := make(chan Command, 8)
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
			if cmd.Op == "ping" {
				timer.Reset(lease)
			}
			select {
			case commands <- cmd:
			case <-ctx.Done():
				return
			}
		}
	})
	send := func(e Event) error {
		if err := Write(output, e); err != nil {
			cancel()
			return errors.New("application stream closed")
		}
		return nil
	}
	if err := send(Event{Ready: Protocol}); err != nil {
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
