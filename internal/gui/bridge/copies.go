package bridge

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
)

// copyTimeout bounds one copy: a build output crossing a WAN tunnel is slow,
// a wedged stream must still end.
const copyTimeout = 15 * time.Minute

// copies runs the copies `fc` and `fo` delegate from inside instances. One
// that reads or writes this machine waits for the user to allow it, unless
// they allowed the instance for the session. An allowance belongs to the
// daemon it was given on: another daemon may have an instance of that name.
type copies struct {
	b *Bridge

	mu      sync.Mutex
	seq     int
	pending []copyRequest
	copyOK  map[string]bool
	openOK  map[string]bool
}

type copyRequest struct {
	ID       string   `json:"id"`
	Fleet    string   `json:"fleet"`
	Instance string   `json:"instance"`
	Src      string   `json:"src"`
	Dst      string   `json:"dst"`
	DstLabel string   `json:"dstLabel"`
	Open     bool     `json:"open"`
	Effects  []string `json:"effects"`
	endpoint string
}

func (r copyRequest) key() string { return r.endpoint + "\x00" + r.Fleet + "/" + r.Instance }

func (r copyRequest) verb() string {
	if r.Open {
		return "open"
	}
	return "copy"
}

func newCopies(b *Bridge) *copies {
	return &copies{b: b, copyOK: map[string]bool{}, openOK: map[string]bool{}}
}

// request handles one delegated copy from the daemon.
func (c *copies) request(ev *fleetgrpc.FileCopy) {
	if ev.GetFleet() == "" || ev.GetInstance() == "" || ev.GetSrc() == "" {
		return
	}
	c.mu.Lock()
	c.seq++
	req := copyRequest{
		ID: strconv.Itoa(c.seq), Fleet: ev.GetFleet(), Instance: ev.GetInstance(),
		Src: ev.GetSrc(), Dst: ev.GetDst(), DstLabel: tui.CopyDestinationLabel(ev.GetDst()), Open: ev.GetOpen(),
		Effects:  tui.CopyHostEffects(ev.GetFleet(), ev.GetInstance(), ev.GetSrc(), ev.GetDst(), ev.GetOpen()),
		endpoint: endpointKey(),
	}
	if !tui.CopyTouchesHost(req.Src, req.Dst) || c.allowedLocked(req) {
		c.mu.Unlock()
		go c.run(req)
		return
	}
	c.pending = append(c.pending, req)
	c.publishLocked()
	c.mu.Unlock()
}

func (c *copies) allowedLocked(req copyRequest) bool {
	if req.Open {
		return c.openOK[req.key()]
	}
	return c.copyOK[req.key()] || c.openOK[req.key()]
}

func (c *copies) publishLocked() { c.b.Retain("copyRequests", append([]copyRequest{}, c.pending...)) }

// drop forgets the requests of the daemon being left.
func (c *copies) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = nil
	c.publishLocked()
}

// decide is the user's answer to request id: once, session or deny.
func (c *copies) decide(id, answer string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	at := -1
	for i, r := range c.pending {
		if r.ID == id {
			at = i
		}
	}
	if at < 0 {
		return fmt.Errorf("that copy request is no longer waiting")
	}
	req := c.pending[at]
	c.pending = append(c.pending[:at], c.pending[at+1:]...)
	switch answer {
	case "once":
		go c.run(req)
	case "session":
		c.copyOK[req.key()] = true
		if req.Open {
			c.openOK[req.key()] = true
		}
		go c.run(req)
		var rest []copyRequest
		for _, r := range c.pending {
			if c.allowedLocked(r) {
				go c.run(r)
				continue
			}
			rest = append(rest, r)
		}
		c.pending = rest
	default:
		c.b.Notify("warning", "Denied %s %s -> %s from %s/%s", req.verb(), req.Src, req.DstLabel, req.Fleet, req.Instance)
	}
	c.publishLocked()
	return nil
}

// run performs a cleared copy on the daemon it came from.
func (c *copies) run(req copyRequest) {
	if req.endpoint != endpointKey() {
		c.b.Notify("warning", "Did not %s %s: the GUI is on another fleet now", req.verb(), req.Src)
		return
	}
	if req.Open {
		c.b.Notify("info", "Copying %s -> %s and opening...", req.Src, req.DstLabel)
	} else {
		c.b.Notify("info", "Copying %s -> %s...", req.Src, req.DstLabel)
	}
	dst := tui.ResolveDelegatedEndpoint(req.Dst, req.Fleet, req.Instance)
	res, err := c.copy(c.b.ctx, tui.ResolveDelegatedEndpoint(req.Src, req.Fleet, req.Instance), dst, tui.DelegatedCopyPolicy())
	dest, opened, openErr := "", false, error(nil)
	if err == nil {
		dest = res.DestPath
		if req.Open {
			dest, openErr = tui.OpenDelivered(dst, dest)
			opened = openErr == nil
		}
	}
	level := "success"
	if err != nil || openErr != nil {
		level = "error"
	}
	c.b.Notify(level, "%s", tui.DelegatedCopyLine(req.Src, req.Dst, dest, opened, err, openErr))
}

func (c *copies) copy(ctx context.Context, src, dst fleetclient.ResolvedEndpoint, policy fleetclient.CopyLocalPolicy) (fleetclient.CopyResult, error) {
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	conn, err := fleetclient.Dial(ctx)
	if err != nil {
		return fleetclient.CopyResult{}, err
	}
	defer conn.Close()
	return fleetclient.Copy(ctx, conn.Service(), src, dst, policy)
}
