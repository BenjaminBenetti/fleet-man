package tap

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestTapLeaseBeforeOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host, helper := net.Pipe()
		defer host.Close()
		done := make(chan error, 1)
		go func() { done <- Run(t.Context(), helper, helper) }()
		synctest.Wait()
		time.Sleep(Lease)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("blocked on a dead parent")
		}
	})
}

func TestStandInAck(t *testing.T) {
	for _, tc := range []struct {
		path, content, reply string
		status               int
	}{
		{"/v1/traces", "application/json", "{}", 200},
		{"/v1/logs", "application/x-protobuf", "", 200},
		{"/opentelemetry.proto.collector.trace.v1.TraceService/Export", "application/grpc", string(make([]byte, 5)), 200},
		{"/opentelemetry.proto.collector.logs.v1.LogsService/Export", "application/grpc", string(make([]byte, 5)), 200},
		{"/other", "application/json", "", 404},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader("data"))
		r.Header.Set("Content-Type", tc.content)
		r.ProtoMajor = 2
		w := httptest.NewRecorder()
		receive(w, r, func() bool { return true })
		if tc.status != w.Code || w.Body.String() != tc.reply {
			t.Errorf("bad response for %s: %d %q", tc.path, w.Code, w.Body.String())
		}
		if tc.content == "application/grpc" && w.Result().Trailer.Get("Grpc-Status") != "0" {
			t.Errorf("no gRPC OK trailer for %s", tc.path)
		}
	}
}

func TestStandInHandover(t *testing.T) {
	for _, path := range []string{"/v1/traces", "/opentelemetry.proto.collector.trace.v1.TraceService/Export"} {
		hasName := true
		owner := aliasOwner{check: func() bool { return hasName }, retire: make(chan struct{})}
		if !owner.confirm() {
			t.Fatal("expected fresh ownership")
		}
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader("data"))
		if strings.HasSuffix(path, "Export") {
			r.ProtoMajor = 2
			r.Header.Set("Content-Type", "application/grpc")
		}
		hasName = false // takeover inside the 40ms polling interval
		w := httptest.NewRecorder()
		receive(w, r, owner.confirm)
		if r.ProtoMajor == 2 {
			if w.Result().Trailer.Get("Grpc-Status") != "14" || w.Body.Len() != 0 {
				t.Fatalf("expected gRPC Unavailable after takeover: %v", w)
			}
		} else if w.Code != http.StatusServiceUnavailable || w.Header().Get("Connection") != "close" {
			t.Fatalf("expected HTTP retry on a fresh connection: %v", w)
		}
		select {
		case <-owner.retire:
		default:
			t.Fatal("did not withdraw immediately")
		}
		hasName = true
		if owner.confirm() {
			t.Fatal("brief DNS collision did not retire the receiver")
		}
	}
}

func TestQueueBounds(t *testing.T) {
	q := NewQueue()
	rec := Record{Body: make([]byte, 1, MaxBody)}
	for range 6 {
		q.Push(rec)
	}
	if !q.Lost() || len(q.Records) != 4 {
		t.Fatalf("byte limit: %d", len(q.Records))
	}
	for len(q.Records) > 0 {
		q.Done(<-q.Records)
	}
	for range cap(q.Records) + 1 {
		q.Push(Record{})
	}
	if !q.Lost() || q.Lost() || q.size.Load() != 0 {
		t.Fatal("count limit or loss signal")
	}
}

func TestReceiverRejectsOversizedHTTPBody(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/traces", strings.NewReader(strings.Repeat("x", MaxBody+1)))
	w := httptest.NewRecorder()
	receive(w, r, func() bool { return true })
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("acknowledged HTTP export larger than the capture limit: %d", w.Code)
	}
}
