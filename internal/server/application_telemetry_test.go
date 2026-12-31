package server

import (
	"bytes"
	"os"
	"path/filepath"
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
		if len(r.Lines) != 1 || r.Lines[0].Text != "hello token=••••••" || r.Lines[0].TraceId != "deadbeefdeadbeefdeadbeefdeadbeef" || r.Sources.Telemetry != "receiving" || !r.Sources.Missed {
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
		if len(r.Lines) != 1 || r.Sources.Telemetry != "none-seen" || r.Lines[0].TraceId != "deadbeefdeadbeefdeadbeefdeadbeef" || bytes.Contains([]byte(r.Lines[0].Text), []byte("SECRET")) {
			t.Fatal("console identity, masking or source status", r)
		}
		a.collect(t, false)
		p.send(t, event)
		if r := a.query(t); len(r.Lines) != 0 || r.Sources.Telemetry != "off" {
			t.Fatal("console history while off", r)
		}
	})
}
