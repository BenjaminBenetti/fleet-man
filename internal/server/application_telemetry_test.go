package server

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func (a *testApplication) collect(t *testing.T, on bool) {
	t.Helper()
	_, err := a.SetApplicationTelemetry(t.Context(), &fleetgrpc.SetApplicationTelemetryRequest{Fleet: "alpha", Instance: "i1", Enabled: on})
	if err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
}

func (a *testApplication) restartHub(t *testing.T) {
	t.Helper()
	old := a.applications
	old.close()
	h := newApplicationHub()
	h.open, h.stage, h.siblings = old.open, old.stage, old.siblings
	a.applications = h
	h.resume(a.bgCtx)
	synctest.Wait()
}

func (a *testApplication) query(t *testing.T) *fleetgrpc.QueryApplicationTelemetryReply {
	t.Helper()
	r, err := a.QueryApplicationTelemetry(t.Context(), &fleetgrpc.QueryApplicationTelemetryRequest{Fleet: "alpha", Instance: "i1", Kind: "logs"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestApplicationTelemetrySourcesAndCaller(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, leave := a.watch(t)
		defer leave()
		<-frames
		p := <-a.opens
		p.hello(t)
		e := appSnapshot("own")
		src := e.Frame.Sources
		const target = "http://test:password@localhost:4317/v1/Traces?key=ABC#fragment"
		src.Telemetry, src.UnservedTarget = "nothing-listening", proto.String(target)
		p.send(t, e)
		if (<-frames).Sources.GetUnservedTarget() != target || a.query(t).Sources.GetUnservedTarget() != target {
			t.Fatal("unserved target missing from map or query")
		}
		src.Telemetry, src.UnservedTarget, src.StandIn, src.Waiting = "none-seen", nil, "otel:4317", proto.Bool(true)
		src.Sampled = true // sampler known only from the exporter configuration
		e.Frame.Nodes = append(e.Frame.Nodes, &fleetgrpc.AppNode{Id: "gateway", Group: "g", Status: "running"})
		e.Routes = []appview.Route{{Network: "private", Node: "n"}, {Network: "private", Node: "gateway", Hosts: []string{"10.0.0.2"}}}
		p.send(t, e)
		if !(<-frames).Sources.GetWaiting() || !a.query(t).Sources.GetWaiting() {
			t.Fatal("missing first listen")
		}
		p.send(t, appview.Event{Export: &tap.Record{Node: "n", Body: []byte(`{"resourceSpans":[{"scopeSpans":[{"spans":[{
			"traceId":"0123456789abcdef0123456789abcdef","spanId":"aabbccdd11223344","kind":2,"name":"GET /?password=ABC",
			"startTimeUnixNano":"1000000000","endTimeUnixNano":"1001000000",
			"attributes":[{"key":"network.peer.address","value":{"stringValue":"10.0.0.2"}},
			  {"key":"db.statement","value":{"stringValue":"SELECT 'ABC'"}},
			  {"key":"url.full","value":{"stringValue":"https://User:Pass@db/?key=ABC#frag"}},
			  {"key":"db.password","value":{"stringValue":"ABC"}}]
		}]}]}]}`)}})
		r, err := a.QueryApplicationTelemetry(t.Context(), &fleetgrpc.QueryApplicationTelemetryRequest{Fleet: "alpha", Instance: "i1", Nodes: []string{"gateway"}})
		if err != nil || r.Sources.GetWaiting() || !r.Sources.GetHasTraces() || len(r.Traces) != 1 || r.Traces[0].Spans[0].GetCaller() != "gateway" {
			t.Fatal("missing verified root caller or stale state", r, err)
		}
		sp := r.Traces[0].Spans[0]
		if sp.Name != "GET /?password=ABC" || r.Traces[0].Name != sp.Name || sp.Attributes["db.statement"] != "SELECT 'ABC'" ||
			sp.Attributes["url.full"] != "https://User:Pass@db/?key=ABC#frag" || sp.Attributes["db.password"] != "ABC" {
			t.Fatal("query changed span text", sp)
		}
		synctest.Wait()
		select {
		case <-time.After(time.Millisecond):
			t.Fatal("map still waiting after trace search returned a request")
		case f := <-frames:
			if !f.Sources.GetHasTraces() || f.Sources.GetWaiting() || len(f.Edges) != 1 || f.Edges[0].From != "gateway" {
				t.Fatal("map and query disagree", f)
			}
		}
		a.collect(t, false)
		if f := <-frames; f.Sources.Telemetry != "off" || !f.Sources.GetHasTraces() || !f.Sources.Sampled || f.Sources.StandIn != "" || len(f.RemovedEdges) != 1 {
			t.Fatal("wrong history flags or activity while off", f)
		}
		leave()
		synctest.Wait()
		time.Sleep(a.applications.linger + time.Second)
		synctest.Wait()
		if len(a.applications.watches) != 0 {
			t.Fatal("kept discovery alive for history")
		}
		r, err = a.QueryApplicationTelemetry(t.Context(), &fleetgrpc.QueryApplicationTelemetryRequest{Fleet: "alpha", Instance: "i1", Nodes: []string{"gateway"}})
		if err != nil || r.Sources.Telemetry != "off" || !r.Sources.GetHasTraces() || !r.Sources.Sampled || len(r.Traces) != 1 || len(a.opens) != 0 {
			t.Fatal("lost idle history or restarted collection", r, err)
		}
		st, err := state.Load()
		if err != nil {
			t.Fatal(err)
		}
		st.Fleets["alpha"].Instances[0].Status = fleet.StatusStopped
		a.applications.onState(st)
		if len(a.applications.histories) != 0 || a.query(t).Sources.GetHasTraces() {
			t.Fatal("retained idle history after stop")
		}
	})
}

func TestApplicationTelemetryLifetime(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		a.restartHub(t)
		if r := a.query(t); r.Sources.Telemetry != "none-seen" || r.Sources.TelemetryDetail == "" || len(a.opens) != 0 {
			t.Fatal("query opened a panel")
		}
		if _, err := a.SetApplicationTelemetry(t.Context(), &fleetgrpc.SetApplicationTelemetryRequest{Fleet: "alpha", Instance: "i1", Enabled: true}); status.Code(err) != codes.FailedPrecondition {
			t.Fatal("enabled before first open")
		}
		frames, leave := a.watch(t)
		<-frames
		p := <-a.opens
		if !p.hello(t).Config.Collect {
			t.Fatal("collection disabled on first open")
		}
		p.send(t, appSnapshot("own"))
		<-frames
		leave()
		synctest.Wait()
		event := appview.Event{Export: &tap.Record{Node: "n", Body: []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"body":{"stringValue":"hello token=SECRET"},"traceId":"deadbeefdeadbeefdeadbeefdeadbeef"}]}]}]}`)}}
		p.send(t, event)
		p.send(t, appview.Event{Export: &tap.Record{Node: "other", Body: event.Export.Body}})
		p.send(t, appview.Event{Export: &tap.Record{Missed: true}})
		r := a.query(t)
		if len(r.Lines) != 1 || r.Lines[0].Text != "hello token=SECRET" || r.Lines[0].TraceId != "deadbeefdeadbeefdeadbeefdeadbeef" || r.Sources.Telemetry != "receiving" || !r.Sources.Missed {
			t.Fatalf("bad query: %v", r)
		}
		dir := state.ApplicationDir("alpha", "i1")
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			b, err := os.ReadFile(filepath.Join(dir, f.Name()))
			if err != nil || bytes.Contains(b, []byte("hello")) || bytes.Contains(b, []byte("SECRET")) || bytes.Contains(b, []byte("deadbeef")) {
				t.Fatal("persisted telemetry")
			}
		}
		a.restartHub(t)
		restored := <-a.opens
		if !restored.hello(t).Config.Collect {
			t.Fatal("did not resume collection")
		}
		restored.send(t, appSnapshot("own"))
		if r := a.query(t); len(r.Lines) != 0 {
			t.Fatal("history survived restart")
		}
		a.collect(t, false)
		if c := restored.next(t, "contexts"); c.Collect {
			t.Fatal("helper did not stop capture")
		}
		restored.send(t, event)
		if r := a.query(t); r.Sources.Telemetry != "off" || len(r.Lines) > 0 {
			t.Fatalf("ingest while off: %v", r)
		}
		a.restartHub(t)
		if len(a.opens) > 0 || a.query(t).Sources.Telemetry != "off" {
			t.Fatal("forgot off")
		}
		view, done := a.watch(t)
		defer done()
		if f := <-view; f.Sources.Telemetry != "off" {
			t.Fatal("new viewer enabled telemetry")
		}
		off := <-a.opens
		if off.hello(t).Config.Collect {
			t.Fatal("started while off")
		}
		off.send(t, appSnapshot("own"))
		<-view
		a.collect(t, true)
		if !off.next(t, "contexts").Collect {
			t.Fatal("no capture after turning back on")
		}
		off.send(t, event)
		time.Sleep(time.Second)
		synctest.Wait()
		if r := a.query(t); len(r.Lines) != 1 {
			t.Fatal("missing after enable")
		}
	})
}

func TestApplicationStopEndsTelemetry(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, cancel := a.watch(t)
		defer cancel()
		<-frames
		p := <-a.opens
		p.hello(t)
		st, err := state.Load()
		if err != nil {
			t.Fatal(err)
		}
		inst := st.Fleets["alpha"].Instances[0]
		inst.Status = fleet.StatusStopped
		a.applications.onState(st)
		synctest.Wait()
		if p, err := preference(applicationKey{"alpha", "i1"}, inst); err != nil || p != nil {
			t.Fatal("resume marker survived stop")
		}
		a.restartHub(t)
		if len(a.opens) != 0 {
			t.Fatal("started collection after stop without a new open")
		}
	})
}

func TestApplicationConsoleHistory(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, leave := a.watch(t)
		defer leave()
		<-frames
		p := <-a.opens
		p.hello(t)
		p.send(t, appSnapshot("own"))
		<-frames
		event := appview.Event{Logs: &fleetgrpc.ApplicationLogsReply{Lines: []*fleetgrpc.AppLogLine{
			{Node: "n", Level: "warn", Time: 11, Text: "trace_id=deadbeefdeadbeefdeadbeefdeadbeef token=SECRET"},
			{Node: "other", Level: "info", Time: 10, Text: "ignored"},
		}}}
		p.send(t, event)
		r := a.query(t)
		if len(r.Lines) != 1 || r.Sources.Telemetry != "none-seen" || r.Lines[0].TraceId != "deadbeefdeadbeefdeadbeefdeadbeef" || r.Lines[0].Text != event.Logs.Lines[0].Text {
			t.Fatal("console identity, text or source status", r)
		}
		a.collect(t, false)
		p.send(t, event)
		if r := a.query(t); len(r.Lines) != 1 || r.Sources.Telemetry != "off" || r.Lines[0].Text != event.Logs.Lines[0].Text {
			t.Fatal("console history while off", r)
		}
		a.collect(t, true)
		p.send(t, event)
		if r := a.query(t); len(r.Lines) != 2 || r.Sources.Telemetry != "none-seen" {
			t.Fatal("reenabling lost the prior log", r)
		}
	})
}

func TestApplicationSharedTelemetry(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, leave := a.watch(t)
		defer leave()
		<-frames
		p := <-a.opens
		p.hello(t)
		p.send(t, appSnapshot("own"))
		<-frames
		// A replacement engine can have identical node ids. Preserve
		// private history without projecting activity onto its namesakes.
		log := appview.Event{Export: &tap.Record{Node: "n", Body: []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"body":{"stringValue":"private"}}]}]}]}`)}}
		p.send(t, log)
		if r := a.query(t); len(r.Lines) != 1 || r.Sources.Telemetry != "receiving" {
			t.Fatalf("private control: %v", r)
		}
		if f := <-frames; f.Sources.Telemetry != "receiving" {
			t.Fatal("missing first private log", f)
		}
		shared := appSnapshot("shared")
		shared.Frame.Sources.StandIn = "old:4317"
		shared.Frame.Edges = []*fleetgrpc.AppEdge{
			{Id: "old", From: "n", To: "n", Source: "sockets"},
			{Id: "valid", From: "n", To: "n", Source: "declared"},
		}
		p.send(t, shared)
		f := <-frames
		if f.Sources.TelemetryDetail != appview.SharedTelemetryDetail || len(f.Edges) != 1 || f.Edges[0].Source != "declared" {
			t.Fatal("unexpected shared view", f)
		}
		for _, enabled := range []bool{true, false, true} {
			a.collect(t, enabled)
			p.send(t, log)
			p.send(t, appview.Event{Export: &tap.Record{Node: "n", TLS: true, Missed: true}})
			p.send(t, appview.Event{Logs: &fleetgrpc.ApplicationLogsReply{Lines: []*fleetgrpc.AppLogLine{
				{Time: 123, Level: "info", Node: "n", Text: "other"},
			}}})
			time.Sleep(time.Second)
			synctest.Wait()
			r := a.query(t)
			s := r.Sources
			if len(r.Lines) != 1 || r.Lines[0].Text != "private" || s.Missed || s.StandIn != "" ||
				enabled && (s.Telemetry != "none-seen" || s.TelemetryDetail != appview.SharedTelemetryDetail) ||
				!enabled && (s.Telemetry != "off" || s.TelemetryDetail != "") {
				t.Fatalf("shared engine enabled=%t: %v", enabled, r)
			}
		}
	})
}

func TestApplicationTelemetryRejectsInvalidQueriesEvenBeforeFirstOpen(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		check := func() {
			t.Helper()
			for _, tc := range []struct {
				req  *fleetgrpc.QueryApplicationTelemetryRequest
				hint string
			}{
				{&fleetgrpc.QueryApplicationTelemetryRequest{Kind: "counters"}, "traces"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{Kind: "logs", Level: "loud"}, "level"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{Kind: "logs", Slowest: true}, "slowest"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{Kind: "traces", Level: "warn"}, "level"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{TraceId: strings.Repeat("g", 32)}, "trace id"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{TraceId: strings.Repeat("0", 32)}, "trace id"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{TraceId: "1234"}, "trace id"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{Until: 12, Since: 13}, "since"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{Text: strings.Repeat("t", 4097)}, "text"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{Nodes: []string{""}}, "node"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{Nodes: []string{strings.Repeat("x", 4097)}}, "node"},
				{&fleetgrpc.QueryApplicationTelemetryRequest{Cursor: "x"}, "cursor"},
			} {
				tc.req.Fleet, tc.req.Instance = "alpha", "i1"
				_, err := a.QueryApplicationTelemetry(t.Context(), tc.req)
				if status.Code(err) != codes.InvalidArgument || !strings.Contains(strings.ToLower(status.Convert(err).Message()), tc.hint) {
					t.Errorf("wanted argument error mentioning %s, got %v", tc.hint, err)
				}
			}
		}
		check()
		if len(a.opens) != 0 {
			t.Fatal("validation opened a viewer")
		}
		v, stop := a.watch(t)
		defer stop()
		<-v
		check()
	})
}

func TestDestroyRetiresTelemetryBeforeStateUpdate(t *testing.T) {
	for _, idle := range []bool{false, true} {
		appTest(t, func(t *testing.T, a *testApplication) {
			v, stop := a.watch(t)
			defer stop()
			<-v
			p := <-a.opens
			p.hello(t)
			p.send(t, appSnapshot("own"))
			<-v
			p.send(t, appview.Event{Logs: &fleetgrpc.ApplicationLogsReply{Lines: []*fleetgrpc.AppLogLine{{Node: "n", Level: "info", Text: "old", Time: 1}}}})
			if len(a.query(t).Lines) != 1 {
				t.Fatal("missing control")
			}
			if idle {
				a.collect(t, false)
				stop()
				synctest.Wait()
				time.Sleep(a.applications.linger + time.Second)
				synctest.Wait()
			}
			// A destroy job removes the workspace and application state
			// before it publishes the new fleet state to listeners.
			a.applications.destroy("alpha", "i1")
			synctest.Wait()
			if len(a.query(t).Lines) != 0 || len(a.applications.histories) != 0 {
				t.Errorf("history still available after destroy (idle=%t)", idle)
			}
		})
	}
}

func TestApplicationDiscardedTelemetryIsReported(t *testing.T) {
	for name, event := range map[string]appview.Event{
		"removed sender":  {Export: &tap.Record{Node: "gone", Body: []byte("data")}},
		"stale console":   {Logs: &fleetgrpc.ApplicationLogsReply{Lines: []*fleetgrpc.AppLogLine{{Node: "gone", Level: "info", Time: 1, Text: "private"}}}},
		"invalid console": {Logs: &fleetgrpc.ApplicationLogsReply{Lines: []*fleetgrpc.AppLogLine{{Node: "n", Level: "unsupported", Time: 1, Text: "private"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			appTest(t, func(t *testing.T, a *testApplication) {
				frames, leave := a.watch(t)
				defer leave()
				<-frames
				p := <-a.opens
				p.hello(t)
				p.send(t, appSnapshot("own"))
				<-frames
				p.send(t, event)
				if r := a.query(t); !r.Sources.Missed || len(r.Lines) != 0 {
					t.Fatal("dropped record not reported", r)
				}
			})
		})
	}
}

func TestApplicationTelemetryDuringInterruption(t *testing.T) {
	for _, cause := range []string{"none", "denied", "disconnect"} {
		t.Run(cause, func(t *testing.T) {
			appTest(t, func(t *testing.T, a *testApplication) {
				frames, leave := a.watch(t)
				defer leave()
				v := appview.NewView(nil)
				v.Apply(<-frames)
				p := <-a.opens
				p.hello(t)
				e := appSnapshot("own")
				e.Frame.Sources.StandIn = "otel:4317"
				e.Frame.Nodes = append(e.Frame.Nodes, &fleetgrpc.AppNode{Id: "db", Group: "g"})
				e.Frame.Edges = []*fleetgrpc.AppEdge{{Id: "link", From: "n", To: "db", Source: "sockets"}}
				p.send(t, e)
				v.Apply(<-frames)
				p.send(t, appview.Event{Export: &tap.Record{Node: "n", Body: []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"eventName":"order"}]}]}]}`)}})
				time.Sleep(time.Second)
				synctest.Wait()
				v.Apply(<-frames)
				if v.Sources.Telemetry != "receiving" || !v.Nodes["n"].GetTelemetry() {
					t.Fatal("control is not live")
				}
				if cause == "disconnect" {
					_ = p.Close()
					synctest.Wait()
				} else {
					p.send(t, appSnapshot(cause))
				}
				v.Apply(<-frames)
				r := a.query(t)
				if len(r.Lines) != 1 || v.Sources.Telemetry != "none-seen" || r.Sources.Telemetry != "none-seen" || v.Sources.StandIn != "" || r.Sources.StandIn != "" || v.Nodes["n"].GetTelemetry() || len(v.Edges) != 0 {
					t.Errorf("stale activity while unavailable: map %v, query %v, edges %v", v.Sources, r.Sources, v.Edges)
				}
			})
		})
	}
}
