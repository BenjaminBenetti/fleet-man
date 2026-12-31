package appview

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
)

const tapLabel = "io.fleet.application.tap"

// The reservation name is shared across observers. Docker's atomic create
// admits only one stand-in for the same network and name.
var tapPrefix = "fleet-app-"

type tapSpec struct {
	mode, alias, network string
	destinations         []string // displayed by the observer, never used to configure the tap
	sockets              bool
	resolver             netip.Addr
	scope                tap.Scope
	members              map[string]bool
}

func (s tapSpec) name(token string) string {
	if s.alias != "" {
		sum := sha256.Sum256([]byte(s.mode + "\x00" + s.alias))
		return fmt.Sprintf("%sreceive-%x", tapPrefix, sum[:12])
	}
	return tapPrefix + "tap-" + token
}

var (
	errTap      = errors.New("could not start the telemetry helper")
	errNoReply  = fmt.Errorf("%w: no reply from Docker", errTap)
	errReserved = errors.New("telemetry name already in use")
	errDNS      = errors.New("could not confirm that the telemetry name is missing")
	errDrain    = errors.New("telemetry handover interrupted")
)

// The engine create API with an empty image is equivalent to FROM scratch
// with --pull never. Nothing is looked up or imported. In particular there
// is no executable selected by a mutable image tag, shell or workspace PATH.
func (s tapSpec) config(token string, userns bool) map[string]any {
	host := map[string]any{
		"NetworkMode": s.mode, "AutoRemove": true, "CapDrop": []string{"ALL"},
		"SecurityOpt": []string{"no-new-privileges"}, "LogConfig": map[string]string{"Type": "none"},
	}
	if userns {
		host["UsernsMode"] = "host"
	}
	cfg := map[string]any{
		"Image": "", "Cmd": []string{"/fleet", "appview", "tap"},
		"OpenStdin": true, "StdinOnce": true, "AttachStdin": true, "AttachStdout": true,
		"Labels": map[string]string{tapLabel: token}, "HostConfig": host,
	}
	if s.sockets {
		// Only the pod's private engine gets a socket reader. It cannot
		// see the pod network or open a packet socket.
		host["PidMode"], host["CgroupnsMode"] = "host", "host"
		cfg["Cmd"] = []string{"/fleet", "appview", "sockets"}
	} else if s.alias == "" {
		host["CapAdd"] = []string{"NET_RAW"}
	}
	return cfg
}

func (d *dockerAPI) tapRequest(ctx context.Context, method, path, kind string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+d.prefix+path, body)
	if err != nil {
		return nil, errTap
	}
	if kind == "upgrade" {
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "tcp")
	} else {
		req.Header.Set("Content-Type", kind)
	}
	r, err := d.client.Do(req)
	if err != nil {
		return nil, errNoReply
	}
	if r.StatusCode == http.StatusSwitchingProtocols || r.StatusCode/100 == 2 {
		return r, nil
	}
	r.Body.Close()
	if r.StatusCode == http.StatusConflict {
		return nil, errReserved
	}
	return nil, errTap
}

// AutoRemove only covers a container after start. Docker can commit a
// create even when its reply times out or is truncated. In that case the
// reservation name and token are the only way to recover the container ID.
func (d *dockerAPI) createTap(ctx context.Context, name, token string, body []byte) (string, error) {
	create, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	r, err := d.tapRequest(create, http.MethodPost, "/containers/create?name="+url.QueryEscape(name), "application/json", bytes.NewReader(body))
	if err == nil {
		var made struct{ ID string }
		err = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&made)
		r.Body.Close()
		if err == nil && len(made.ID) == 64 && dockerID.MatchString(made.ID) {
			return made.ID, nil
		}
	} else if !errors.Is(err, errNoReply) {
		return "", err
	}
	stop()
	// Only remove a matching, unstarted container. Never force a
	// running one off its network after an ambiguous response.
	c := creation{Socket: d.socket, Name: name, Token: token}
	_ = c.cleanup(context.Background())
	return "", errTap
}

// Copy the pinned, already-running Linux executable only. No mount of the
// engine host or user's volumes is needed. The rootfs dies with --rm.
func (d *dockerAPI) stageTap(ctx context.Context, path string) error {
	f, err := os.Open("/proc/self/exe")
	if err != nil {
		return errTap
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return errTap
	}
	var head bytes.Buffer
	t := tar.NewWriter(&head)
	if t.WriteHeader(&tar.Header{Name: "fleet", Size: stat.Size(), Mode: 0555}) != nil {
		return errTap
	}
	// Complete the last 512-byte block, followed by two zero blocks.
	body := io.MultiReader(&head, f, bytes.NewReader(make([]byte, 1024+(-stat.Size()&511))))
	r, err := d.tapRequest(ctx, http.MethodPut, path+"/archive?path=/", "application/x-tar", body)
	if err != nil {
		return errTap
	}
	r.Body.Close()
	return nil
}

// AutoRemove covers exits and a lost parent. Also remove an unstarted or
// frozen helper on cancellation. A container name alone never grants us
// permission to remove it, including when two fleets race for an alias.
func (d *dockerAPI) removeTap(id, token string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := "/containers/" + id
	var i struct {
		ID     string
		Config struct{ Labels map[string]string }
	}
	if d.get(ctx, path+"/json", &i) != nil || i.ID != id || i.Config.Labels[tapLabel] != token {
		return
	}
	if r, err := d.request(ctx, http.MethodDelete, path+"?force=1"); err == nil {
		r.Body.Close()
	}
}

func (d *dockerAPI) runTap(ctx context.Context, s tapSpec, userns bool, changes <-chan tap.Scope, h handover, emit func(tap.Record)) error {
	if d.libpod != nil && s.alias != "" {
		s.resolver = d.libpod.podmanResolver(ctx, s.mode)
		if !s.resolver.IsValid() {
			return errDNS
		}
	}
	session := &tapSession{changes: changes, handover: h, tapSpec: s, api: d}
	err := session.launch(ctx, userns, emit)
	if session.reused {
		return nil
	}
	if err == nil || errors.Is(err, errDrain) || ctx.Err() != nil || s.alias == "" || time.Since(session.renewed) >= tap.Lease {
		return err
	}
	// The receiver can give up the alias on its own while this
	// observer stalls or Docker is still starting the collector.
	// Wait without holding a network endpoint. Only a fresh,
	// scoped inventory can authorize a replacement.
	if session.route == nil && time.Since(session.lost) < tap.Lease {
		wait, cancel := context.WithDeadline(ctx, session.renewed.Add(tap.Lease))
		session.route = session.approved(wait, session.lost.Add(tap.DrainLimit))
		cancel()
		if session.reused {
			return nil
		}
	}
	// A frozen or killed relay can strand clients until their next DNS
	// lookup. Replace it once, without the alias or a fresh deadline.
	if session.route != nil && time.Until(session.route.Until) > time.Second {
		// AutoRemove can still hold the reservation when attach ends.
		until := time.Now().Add(2 * time.Second)
		for ctx.Err() == nil {
			err = session.launch(ctx, userns, emit)
			if !errors.Is(err, errReserved) || time.Now().After(until) {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	return err
}

// Attach before starting. The request owns stdin (StdinOnce), so losing
// either end also takes the helper down without another API request.
func (session *tapSession) launch(ctx context.Context, userns bool, emit func(tap.Record)) error {
	return session.withTap(ctx, userns, func(pipe io.ReadWriteCloser) error {
		err := session.stream(ctx, pipe, emit)
		if err != nil && !errors.Is(err, errDrain) && session.route != nil && ctx.Err() == nil {
			session.api.releaseReceiver(session.mode, session.id)
		}
		return err
	})
}

func (session *tapSession) withTap(ctx context.Context, userns bool, run func(io.ReadWriteCloser) error) error {
	d, s := session.api, session.tapSpec
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return errTap
	}
	token := fmt.Sprintf("%x", b)
	initial := s
	if session.route != nil && d.libpod == nil {
		// Docker can finish a slow start after a concurrent Compose
		// shutdown has already removed all other network members.
		// Start isolated and join only if the handover is still live.
		initial.mode = "none"
	}
	creator, config := d, initial.config(token, userns)
	if d.libpod != nil {
		creator = d.libpod
		var err error
		config, err = creator.podmanConfig(ctx, s, token, session.local)
		if err != nil {
			return err
		}
		if os.Mkdir(podmanRoot(token), 0700) != nil {
			return errTap
		}
		defer os.RemoveAll(podmanRoot(token))
	}
	body, err := json.Marshal(config)
	if err != nil {
		return errTap
	}
	disarm, err := d.guardCreation(s, token)
	if err != nil {
		return err
	}
	defer disarm()
	if d.libpod != nil {
		if err := stagePodman(token); err != nil {
			return err
		}
	}
	id, err := creator.createTap(ctx, s.name(token), token, body)
	if err != nil {
		return err
	}
	session.id, session.token = id, token
	defer d.removeTap(id, token)
	path := "/containers/" + id
	start, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if d.libpod == nil {
		if err := d.stageTap(start, path); err != nil {
			return err
		}
	}
	r, err := d.tapRequest(ctx, http.MethodPost, path+"/attach?stream=1&stdin=1&stdout=1", "upgrade", nil)
	if err != nil {
		return errTap
	}
	defer r.Body.Close()
	pipe, ok := r.Body.(io.ReadWriteCloser)
	if !ok || r.StatusCode != http.StatusSwitchingProtocols {
		return errTap
	}
	closed := make(chan struct{})
	closePipe := context.AfterFunc(ctx, func() {
		defer close(closed)
		_ = pipe.Close()
		// Don't make Compose down wait for Docker's process cleanup.
		if s.alias != "" {
			d.releaseReceiver(s.mode, id)
		}
	})
	defer func() {
		if !closePipe() {
			<-closed
		}
	}()
	r, err = d.request(start, http.MethodPost, path+"/start")
	if err != nil {
		return errTap
	}
	r.Body.Close()
	if session.route != nil {
		if d.libpod != nil {
			if !session.relayAttached(start) {
				return errTap
			}
		} else if d.leaveNetwork(start, "none", id) != nil || !session.attachRelay(start) {
			return errTap
		}
	}
	cancel()
	if d.libpod != nil {
		// The running process holds its executable open.
		_ = os.RemoveAll(podmanRoot(token))
	}
	// A passive tap holds no network. Its own lease and AutoRemove
	// suffice as soon as the process has started.
	if s.alias == "" {
		disarm()
	}
	return run(pipe)
}

// Docker's non-TTY attach stream prefixes each write with an 8-byte
// multiplex header. Stderr is never requested, forwarded or logged.
type dockerStdout struct {
	r    io.Reader
	left uint32
}

func (r *dockerStdout) Read(p []byte) (int, error) {
	for r.left == 0 {
		var h [8]byte
		if _, err := io.ReadFull(r.r, h[:]); err != nil {
			return 0, err
		}
		if h[0] != 1 || h[1]|h[2]|h[3] != 0 {
			return 0, errTap
		}
		r.left = binary.BigEndian.Uint32(h[4:])
	}
	n, err := r.r.Read(p[:min(len(p), int(r.left))])
	r.left -= uint32(n)
	return n, err
}

// One session spans the optional change from receiver to relay. Only
// the command writer changes its scope and approved route while attached.
type tapSession struct {
	tapSpec
	handover
	api           *dockerAPI
	id, token     string
	changes       <-chan tap.Scope
	local         []netip.Addr
	reused        bool
	lost, renewed time.Time
	route         *tap.Drain
}

func (session *tapSession) stream(ctx context.Context, pipe io.ReadWriteCloser, emit func(tap.Record)) error {
	s := session.tapSpec
	commands := json.NewEncoder(pipe)
	counter := tap.NewCounter(&dockerStdout{r: bufio.NewReaderSize(pipe, 32<<10)})
	open := tap.Control{Scope: &session.scope, Drain: session.route}
	if s.alias != "" && session.route == nil {
		open.Alias = s.alias
		if commands.Encode(tap.Control{Probe: s.alias, Resolver: s.resolver}) != nil {
			return errTap
		}
		answer, err := tap.Read(counter)
		if err != nil {
			return errTap
		}
		if !answer.Ready {
			return errDNS
		}
		if err := session.api.assignAlias(ctx, s, session.id); err != nil {
			return err
		}
		current, paused := session.endpoint(ctx)
		session.local = current.addresses()
		if paused || current.NetworkID != s.mode || len(session.local) == 0 || !current.named(s.alias) {
			return errTap
		}
	}
	if err := commands.Encode(open); err != nil {
		return errTap
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	withdrawn := make(chan time.Time, 1)
	var pulse chan struct{}
	if s.alias != "" {
		pulse = make(chan struct{}, 1)
	}
	go func() {
		defer close(done)
		defer pipe.Close()
		session.control(ctx, commands, counter.Acks, pulse, withdrawn)
		// After a long pause the watchdog or a failed ping can win
		// the race with a final withdrawal already in Docker's pipe.
		// Give the reader one heartbeat to consume it before forcing
		// the connection closed. Cancellation still closes immediately.
		if pulse != nil && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-time.After(tap.ReceiverHeartbeat):
			}
		}
	}()
	defer func() { cancel(); _ = pipe.Close(); <-done }()
	retired := open.Drain != nil
	for {
		record, err := tap.Read(counter)
		if err != nil {
			return err
		}
		if pulse != nil {
			select {
			case pulse <- struct{}{}:
			default:
			}
			if record.LostAlias != 0 && !retired {
				session.lost = time.UnixMilli(record.LostAlias)
				session.request()
			}
			if record.Drained {
				if record.DrainFailed {
					return errDrain
				}
				return nil
			}
			if record.DrainUntil != 0 && !retired {
				retired = true
				end := time.UnixMilli(record.DrainUntil)
				session.lost = end.Add(-tap.DrainLimit)
				withdrawn <- end
			}
			if !record.Ready {
				continue
			}
		}
		emit(*record)
	}
}

func (session *tapSession) control(ctx context.Context, commands *json.Encoder, acks <-chan uint64, pulse <-chan struct{}, withdrawn <-chan time.Time) {
	session.renewed = time.Now()
	tick := time.NewTicker(tap.Lease / 3)
	defer tick.Stop()
	var timeout <-chan time.Time
	var watchdog *time.Timer
	if pulse != nil {
		watchdog = time.NewTimer(tap.Lease)
		defer watchdog.Stop()
		timeout = watchdog.C
	}
	woke := false
	withdraw := session.withdraw
	if session.route != nil {
		withdraw = nil
	}
	for {
		var cmd tap.Control
		select {
		case <-ctx.Done():
			return
		case ping := <-tick.C:
			if time.Since(session.renewed) >= tap.Lease {
				return
			}
			session.renewed = ping
			cmd.Ping = true
		case <-pulse:
			// One wakeup per stall. A heartbeat proves the receiver
			// recovered, so a later pause can keep its connections too.
			woke = false
			watchdog.Reset(time.Second)
			continue
		case <-timeout:
			if (session.route == nil && withdraw != nil) || woke || !session.wakeReceiver(ctx) {
				return
			}
			woke = true
			watchdog.Reset(time.Second)
			continue
		case cmd.Ack = <-acks:
		case next := <-session.changes:
			session.scope = next
			cmd.Scope = &next
		case <-withdraw:
			cmd.Withdraw = true
			withdraw = nil
			watchdog.Reset(250 * time.Millisecond)
		case until := <-withdrawn:
			if !session.rejoin(ctx, until, func() error { return commands.Encode(tap.Control{Detached: true}) }) {
				return
			}
			watchdog.Reset(time.Second)
			cmd.Drain = session.route
		}
		if commands.Encode(cmd) != nil {
			return
		}
	}
}

func (d *dockerAPI) releaseReceiver(network, id string) {
	// Podman removes the DNS record during container cleanup. A concurrent
	// disconnect after exit can lose the endpoint before Netavark removes
	// its alias. Let AutoRemove (or our deferred removal) do both.
	if d.libpod != nil {
		return
	}
	// A paused process cannot close its TCP sockets on stdin EOF.
	// Removing its address first would strand clients on those sockets.
	// Let the deferred remove terminate the paused receiver directly.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var i struct {
		ID    string
		State struct{ Paused bool }
	}
	if d.get(ctx, "/containers/"+id+"/json", &i) == nil && i.ID == id && !i.State.Paused {
		_ = d.leaveNetwork(ctx, network, id)
	}
}

func (d *dockerAPI) leaveNetwork(ctx context.Context, network, id string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"Container": id})
	r, err := d.tapRequest(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/disconnect", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Body.Close()
	return nil
}

// Docker sets aliases on connect. Reconnect only the helper we just
// created, after its negative lookup on the same network. The process
// verifies sole ownership again before it opens any listener.
func (d *dockerAPI) assignAlias(ctx context.Context, s tapSpec, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := d.leaveNetwork(ctx, s.mode, id); err != nil {
		return err
	}
	return d.connectTap(ctx, s.mode, id, map[string]any{"Aliases": []string{s.alias}})
}

func (d *dockerAPI) connectTap(ctx context.Context, network, id string, endpoint map[string]any) error {
	body, _ := json.Marshal(map[string]any{"Container": id, "EndpointConfig": endpoint})
	r, err := d.tapRequest(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/connect", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Body.Close()
	return nil
}
