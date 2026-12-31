package appview

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSidecarScope(t *testing.T) {
	relay := tapSpec{mode: "none", alias: "collector"}.config("relay", false)
	if relay["HostConfig"].(map[string]any)["PidMode"] != nil || relay["Cmd"].([]string)[2] != "tap" {
		t.Error("a disconnected relay must never run as a socket reader")
	}
	host := tapSpec{mode: "host"}.config("tap", false)["HostConfig"].(map[string]any)
	if host["PidMode"] != nil {
		t.Fatal("packet capture must not join the PID namespace")
	}
	reader := tapSpec{mode: "none", sockets: true}.config("read", false)
	h := reader["HostConfig"].(map[string]any)
	if h["PidMode"] != "host" || h["CgroupnsMode"] != "host" || h["NetworkMode"] != "none" ||
		h["CapAdd"] != nil || h["Binds"] != nil || h["Privileged"] != nil || h["CapDrop"].([]string)[0] != "ALL" {
		t.Fatal("need a networkless, unprivileged socket reader on the private sidecar", h)
	}
}

func TestSidecarSample(t *testing.T) {
	now := time.Now()
	cs := []container{socketContainer("a", "api", "10.0.0.2", now), socketContainer("b", "cache", "10.0.0.3", now)}
	proc := t.TempDir()
	for i := range cs {
		cs[i].PID = i + 42
		p := filepath.Join(proc, strconv.Itoa(cs[i].PID))
		if err := os.MkdirAll(filepath.Join(p, "net"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "cgroup"), []byte("0::/docker/"+cs[i].ID+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		row := "0: 00000000:1F90 00000000:0000 0A - -\n"
		if i == 0 {
			row = strings.Repeat("0: 0200000A:0011 0300000A:1F90 01 - -\n", 1000) + "1: 0200000A:0011 0400000A:1F90 01 - -\n"
		}
		if err := os.WriteFile(filepath.Join(p, "net/tcp"), []byte(row), 0600); err != nil {
			t.Fatal(err)
		}
	}
	q := socketTargets(cs, ownership(nil).observe(cs, now))
	wire, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	var request socketQuery
	if err = json.Unmarshal(wire, &request); err != nil {
		t.Fatal(err)
	}
	res := request.sample(proc)
	if res.Partial || len(res.Pairs) != 1 || res.Pairs[0] != (connection{0, 1, netip.MustParseAddrPort("10.0.0.3:8080")}) {
		t.Fatal(res)
	}
	request.Processes[0].ID = strings.Repeat("f", 64)
	if bad := request.sample(proc); !bad.Partial || len(bad.Pairs) != 0 {
		t.Fatal("used a recycled PID", bad)
	}

	// A stop, new run or newly joined network must also invalidate an
	// in-flight reply. A shared engine can never launch the reader.
	ctx, cancel := context.WithCancel(t.Context())
	reader := &socketReader{cancel: cancel, requests: make(chan *socketQuery, 1), current: q}
	w := &captureWatch{reader: reader, plan: capturePlan{owners: ownership(nil).observe(cs, now)}}
	w.sampled(socketResult{reader, q, res})
	if len(reader.reply.Pairs) != 1 {
		t.Fatal("lost sample")
	}
	cs[1].ID = strings.Repeat("e", 64)
	w.plan.owners = w.plan.owners.observe(cs, now.Add(time.Second))
	engine := engineUpdate{sidecar: true, Engine: "own", Containers: cs}
	w.sampleSidecar(engine)
	w.sampled(socketResult{reader, q, res})
	if len(reader.reply.Pairs) != 0 {
		t.Fatal("used stale sample")
	}
	cs = append(cs, container{Mode: "container:" + cs[1].ID, Node: cs[0].Node})
	if got := socketTargets(cs, w.plan.owners); got.Processes[1].PID != 0 {
		t.Fatal("included an ambiguous namespace")
	}
	engine.Engine = "shared"
	w.sampleSidecar(engine)
	if w.reader != nil || ctx.Err() == nil {
		t.Fatal("kept reader on a shared engine")
	}
}

func TestSidecarRefreshesSocketsWithCollectionOff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	w := newCaptureWatch(ctx, &wg)
	now := time.Now()
	cs := []container{socketContainer("a", "api", "10.0.0.2", now), socketContainer("b", "cache", "10.0.0.3", now)}
	cs[0].PID, cs[1].PID = 41, 42
	engine := engineUpdate{api: newDockerAPI(filepath.Join(t.TempDir(), "no-socket")), sidecar: true, Engine: "own", Containers: cs}
	w.api = engine.api
	w.plan.specs = map[string]tapSpec{"capture": {mode: "host"}}
	requests := make(chan *socketQuery, 1)
	w.reader = &socketReader{cancel: cancel, requests: requests}
	for _, pid := range []int{42, 52} {
		cs[1].PID = pid
		w.update(false, engine)
		if len(w.jobs) != 0 || w.plan.specs != nil {
			t.Fatal("started capture while off")
		}
		select {
		case q := <-requests:
			if q.Processes[1].PID != pid {
				t.Fatal("stale sidecar process")
			}
			if len(w.socketLinks(engine)) != 0 {
				t.Fatal("kept a connection to the previous process")
			}
			res := socketReply{Pairs: []connection{{0, 1, netip.MustParseAddrPort("10.0.0.3:8080")}}}
			w.sampled(socketResult{w.reader, q, res})
			if _, ok := w.socketLinks(engine)[link{cs[0].nodeID(), cs[1].nodeID()}]; !ok {
				t.Fatal("missing socket edge with telemetry off")
			}
		default:
			t.Fatal("stopped sampling the private sidecar when collection was turned off")
		}
	}
}

func TestSidecarFailureBacksOff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	w := newCaptureWatch(ctx, &wg)
	cs := []container{socketContainer("a", "api", "10.0.0.2", time.Now())}
	w.plan.owners = ownership(nil).observe(cs, time.Now())
	engine := engineUpdate{api: newDockerAPI(filepath.Join(t.TempDir(), "no-socket")), sidecar: true, Engine: "own", Containers: cs}
	w.reader = &socketReader{}
	w.sampled(socketResult{reader: w.reader})
	w.plan.detail = ""
	// An immediate event (including teardown of the failed probe)
	// must not create a new container or hide the explanation.
	w.sampleSidecar(engine)
	if w.reader != nil || !strings.Contains(w.plan.detail, "sidecar") {
		t.Error("retried immediately or lost the reason")
	}
}
