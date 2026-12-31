package appview

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	metrics "go.opentelemetry.io/proto/otlp/metrics/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

func field(k, v string) *common.KeyValue {
	return &common.KeyValue{Key: k, Value: &common.AnyValue{Value: &common.AnyValue_StringValue{StringValue: v}}}
}

func otlpSpan() *trace.Span {
	return &trace.Span{TraceId: bytes.Repeat([]byte{0xab}, 16), SpanId: bytes.Repeat([]byte{0xcd}, 8), ParentSpanId: bytes.Repeat([]byte{1}, 8),
		StartTimeUnixNano: 1234567890123456789, EndTimeUnixNano: 1234567890124956789,
		Name: "GET /items", Kind: trace.Span_SPAN_KIND_CLIENT, Flags: 1,
		Attributes: []*common.KeyValue{field("http.url", "http://db:8000/route?foo=SECRET"), field("http.status_code", "503"),
			field("http.request.header.something", "SECRET"), field("db.statement", "select 'SECRET'"),
			field("message", "Bearer SECRET"), field("apiKey", "SECRET"), field("note", "useful")},
	}
}

func otlpData(t *testing.T, m proto.Message, zipped bool) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if !zipped {
		return b
	}
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestDecodeOTLP(t *testing.T) {
	routes := NewRoutes([]Route{
		{"store", "api", []string{"api", "10.0.1.2"}}, {"store", "database", []string{"db", "10.0.1.3"}},
		{"other", "unrelated", []string{"db"}},
	})
	for _, zipped := range []bool{false, true} {
		s := otlpSpan()
		traces := &trace.TracesData{ResourceSpans: []*trace.ResourceSpans{{ScopeSpans: []*trace.ScopeSpans{{Spans: []*trace.Span{s}}}}}}
		b := DecodeOTLP(&tap.Record{Node: "api", Body: otlpData(t, traces, zipped)}, routes, time.Now())
		if b.Missed || b.Sampled || len(b.Spans) != 1 {
			t.Fatalf("missing trace: %+v", b)
		}
		a := b.Spans[0]
		sp := a.Span
		if a.TraceID != hex.EncodeToString(s.TraceId) || a.Start != int64(s.StartTimeUnixNano) || sp.Id != hex.EncodeToString(s.SpanId) || sp.Parent != hex.EncodeToString(s.ParentSpanId) ||
			sp.Duration != 1.5 || sp.Kind != "client" || sp.Error != "HTTP 503" || sp.Node != "api" || sp.Peer != "database" || sp.Attributes["note"] != "useful" {
			t.Fatalf("bad span: %+v", a)
		}
		raw, _ := json.Marshal(b)
		if bytes.Contains(raw, []byte("SECRET")) {
			t.Errorf("unmasked span: %s", raw)
		}
		s.TraceState = "ot=th:8"
		s.Kind = trace.Span_SPAN_KIND_SERVER
		s.Attributes = []*common.KeyValue{field("network.peer.address", "10.0.1.3")}
		b = DecodeOTLP(&tap.Record{Node: "api", Body: otlpData(t, traces, zipped)}, routes, time.Now())
		if !b.Sampled || len(b.Spans) != 1 || b.Spans[0].Caller != "database" {
			t.Fatalf("server: %+v", b)
		}

		kv := &common.AnyValue{Value: &common.AnyValue_KvlistValue{KvlistValue: &common.KeyValueList{Values: []*common.KeyValue{
			field("accessToken", "SECRET"), field("key", "visible"),
		}}}}
		l := &logs.LogsData{ResourceLogs: []*logs.ResourceLogs{{ScopeLogs: []*logs.ScopeLogs{{LogRecords: []*logs.LogRecord{
			{TimeUnixNano: s.StartTimeUnixNano, TraceId: s.TraceId, SeverityNumber: logs.SeverityNumber_SEVERITY_NUMBER_WARN, Body: kv},
			{ObservedTimeUnixNano: s.EndTimeUnixNano, SeverityText: "ERROR", Body: field("", strings.Repeat("é", maxLogChars+2)).Value},
		}}}}}}
		b = DecodeOTLP(&tap.Record{Node: "api", Body: otlpData(t, l, zipped)}, routes, time.Now())
		if b.Missed || len(b.Logs) != 2 {
			t.Fatal("lost log")
		}
		first, last := b.Logs[0], b.Logs[1]
		if first.TraceId != a.TraceID || first.Level != "warn" || first.Time != 1234567890123 || strings.Contains(first.Text, "SECRET") || !strings.Contains(first.Text, "visible") {
			t.Errorf("log: %v", first)
		}
		if last.Level != "error" || last.Cut != 2 || !utf8.ValidString(last.Text) || last.Time != 1234567890124 {
			t.Error("wrong severity, time or truncation")
		}
	}
}

func TestOTLPLogCutCountsCharacters(t *testing.T) {
	// The first byte limit falls inside a three- or four-byte rune.
	for _, text := range []string{strings.Repeat("★", 30000), "x" + strings.Repeat("🍎", maxLogChars+1)} {
		body, cut := logBody(&logs.LogRecord{Body: field("", text).Value})
		want := utf8.RuneCountInString(text) - maxLogChars
		if int(cut) != want || utf8.RuneCountInString(body) != maxLogChars || !strings.HasPrefix(text, body) {
			t.Errorf("kept %d characters and reported %d omitted, want %d omitted", utf8.RuneCountInString(body), cut, want)
		}
	}
}

func TestOTLPJSON(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	const body = `{"resourceSpans":[{"scopeSpans":[{"spans":[{
	"traceId":"0123456789abcdef0123456789ABCDEF","spanId":"aabbccdd11223344","name":"GET /x",
	"kind":3,"startTimeUnixNano":"1000000000000000001","endTimeUnixNano":"1000000000000000002",
	"attributes":[{"key":"server.address","value":{"stringValue":"redis"}},{"key":"token","value":{"stringValue":"SECRET"}}]
	}]}]}]}`
	const line = `{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"traceId":"0123456789abcdef0123456789abcdef","severityNumber":17,"body":{"stringValue":"failed token=SECRET"}}]}]}]}`
	routes := NewRoutes([]Route{{"private", "x", nil}, {"private", "y", []string{"redis"}}})
	decode := func(payload string) Batch {
		return DecodeOTLP(&tap.Record{Node: "x", Body: []byte(payload)}, routes, time.UnixMilli(123))
	}
	b := decode(body)
	if b.Missed || len(b.Spans) != 1 || b.Spans[0].TraceID != id || b.Spans[0].Span.Peer != "y" || b.Spans[0].Span.Duration != 1e-6 || b.Spans[0].Span.Attributes["token"] != hidden {
		t.Fatalf("json trace %+v", b)
	}
	b = decode(line)
	if b.Missed || len(b.Logs) != 1 || b.Logs[0].TraceId != id || b.Logs[0].Time != 123 || b.Logs[0].Level != "error" || strings.Contains(b.Logs[0].Text, "SECRET") {
		t.Fatalf("json log %+v", b)
	}
	for _, bad := range []string{strings.Replace(body, "aabbccdd", "invalid!", 1), "{", "\x1f\x8b", "\xff\xff"} {
		if b := decode(bad); !b.Missed || len(b.Spans)+len(b.Logs) != 0 {
			t.Fatalf("accepted invalid data: %+v", b)
		}
	}
}

func TestLogTraceID(t *testing.T) {
	const id = "b1b1b1b1aabbccddccdd001123456789"
	for _, line := range []string{"trace_id=" + id, `{"traceId":"` + strings.ToUpper(id) + `"}`, "traceparent: 00-" + id + "-aabbccdd00112233-01"} {
		if logTraceID(line) != id {
			t.Error("missed id in", line)
		}
	}
	if logTraceID("token="+id) != "" || logTraceID("trace_id="+strings.Repeat("0", 32)) != "" {
		t.Fatal("false trace id")
	}
}

func TestRouteScope(t *testing.T) {
	r := NewRoutes([]Route{{"left", "a", nil}, {"left", "b", []string{"db"}}, {"right", "c", []string{"db"}}, {"right", "a", nil}})
	if r.peer("a", map[string]string{"server.address": "db"}) != "" {
		t.Fatal("ambiguous host")
	}
	if got := r.peer("a", map[string]string{"url.full": "https://example.com/items?from=user"}); got != "external/example.com" {
		t.Fatal(got)
	}
	r = NewRoutes([]Route{{"left", "app", nil}, {"left", "a", []string{"10.0.0.2"}}, {"left", "b", []string{"10.0.0.3"}}})
	if got := r.caller("app", "server", map[string]string{"network.peer.address": "10.0.0.2", "client.address": "10.0.0.3"}); got != "" {
		t.Fatal("conflicting callers", got)
	}
}

func FuzzDecodeOTLP(f *testing.F) {
	f.Add([]byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{}]}]}]}`))
	f.Add([]byte{10, 2, 18, 0})
	f.Fuzz(func(t *testing.T, data []byte) { DecodeOTLP(&tap.Record{Node: "source", Body: data}, nil, time.Now()) })
}

func TestMaskedTelemetryValues(t *testing.T) {
	for _, key := range []string{"clientSecret", "refreshToken", "HTTP.REQuest.Header.foo", "sessionId", "db.query.parameter.1", "process.command_args", "process.environment", "rpc.grpc.request.metadata.e", "messaging.message.body"} {
		if attributeValue(field(key, "marker-secret"), "", 0) != hidden {
			t.Errorf("unmasked %s", key)
		}
	}
	body := "query failed: SELECT account\nFROM users WHERE code='marker-secret'"
	if text, _ := logBody(&logs.LogRecord{Body: field("", body).Value}); text != hidden {
		t.Errorf("unmasked SQL: %s", text)
	}
	large := strings.Repeat("q", 8192)
	if text := attributeValue(field("opaque", large), "", 0); text != "…" {
		t.Error("large attribute was retained")
	}
	if text := attributeValue(field("URL.FULL", "http://example.test/item?private=marker-secret"), "", 0); text != "http://example.test/item" {
		t.Error("query in URL")
	}
}

func TestApplicationProcessDetailsStayPrivate(t *testing.T) {
	for _, key := range []string{"env", "argv", "process.env", "process.argv", "process.env.REGION", "process.command_args.1", "process.command_args[2]"} {
		if got := attributeValue(field(key, "QA-CANARY"), "", 0); got != hidden {
			t.Errorf("unmasked attribute %s", key)
		}
	}
	for _, body := range []string{
		`{"env":{"REGION":"QA-CANARY"}}`, `{"argv":["node","QA-CANARY"]}`,
		`process.env.REGION=QA-CANARY`, `process.command_args.1=QA-CANARY`, `process.command_args[1]=QA-CANARY`,
		`process.command_line=server start QA-CANARY`, `argv=server start QA-CANARY`,
	} {
		if strings.Contains(MaskedText(body), "QA-CANARY") {
			t.Errorf("unmasked application text: %s", body)
		}
	}
}

func TestOTLPFormatDetection(t *testing.T) {
	// Field 1 with a 123-byte resource starts with '\n', '{', just
	// like an indented JSON request.
	s := otlpSpan()
	s.Attributes = nil
	resource := &trace.ResourceSpans{ScopeSpans: []*trace.ScopeSpans{{Spans: []*trace.Span{s}}}}
	s.Name += strings.Repeat("x", 123-proto.Size(resource))
	if proto.Size(resource) != 123 {
		t.Fatal("fixture no longer has the ambiguous length")
	}
	for _, zipped := range []bool{false, true} {
		body := otlpData(t, &trace.TracesData{ResourceSpans: []*trace.ResourceSpans{resource}}, zipped)
		b := DecodeOTLP(&tap.Record{Node: "api", Signal: "traces", Body: body}, nil, time.Now())
		if b.Missed || len(b.Spans) != 1 || b.Spans[0].Span.Name != s.Name {
			t.Errorf("lost protobuf request (gzip %t)", zipped)
		}
	}
	b := DecodeOTLP(&tap.Record{Node: "api", Body: []byte("\n " + `{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"eventName":"start"}]}]}]}`)}, nil, time.Now())
	if b.Missed || len(b.Logs) != 1 || b.Logs[0].Text != "start" {
		t.Error("lost indented JSON")
	}
}

func TestOTLPPartialBatch(t *testing.T) {
	// A malformed record has its own length. We can still read its
	// siblings. The same applies to an invalid id in a JSON record.
	good := otlpSpan()
	bad := otlpSpan()
	bad.Name = "bad"
	wire := otlpData(t, &trace.TracesData{ResourceSpans: []*trace.ResourceSpans{{ScopeSpans: []*trace.ScopeSpans{{Spans: []*trace.Span{bad, good}}}}}}, false)
	wire = bytes.Replace(wire, []byte("bad"), []byte{0xff, 0xff, 0xff}, 1)
	b := DecodeOTLP(&tap.Record{Node: "api", Signal: "traces", Body: wire}, nil, time.Now())
	if !b.Missed || len(b.Spans) != 1 || b.Spans[0].Span.Name != good.Name {
		t.Errorf("protobuf lost rest of batch: %+v", b)
	}
	const data = `{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"traceId":"!"},{"eventName":"valid"}]}]}]}`
	b = DecodeOTLP(&tap.Record{Node: "api", Body: []byte(data)}, nil, time.Now())
	if !b.Missed || len(b.Logs) != 1 || b.Logs[0].Text != "valid" {
		t.Errorf("json lost rest of batch: %+v", b)
	}
}

func TestOTLPSignalWithoutHeaders(t *testing.T) {
	wire := otlpData(t, &logs.LogsData{ResourceLogs: []*logs.ResourceLogs{{ScopeLogs: []*logs.ScopeLogs{{LogRecords: []*logs.LogRecord{
		{EventName: "checkout", SeverityText: "error"}, {TimeUnixNano: 123, EventName: "confirmed"},
	}}}}}}, false)
	b := DecodeOTLP(&tap.Record{Node: "api", Body: wire}, nil, time.Now())
	if b.Missed || len(b.Logs) != 2 || b.Logs[0].Text != "checkout" || b.Logs[0].Level != "error" {
		t.Errorf("lost bodyless event: %+v", b)
	}
	s := otlpSpan()
	s.SpanId = nil
	wire = otlpData(t, &trace.TracesData{ResourceSpans: []*trace.ResourceSpans{{ScopeSpans: []*trace.ScopeSpans{{Spans: []*trace.Span{s}}}}}}, false)
	if b := DecodeOTLP(&tap.Record{Node: "api", Body: wire}, nil, time.Now()); !b.Missed {
		t.Errorf("unreported malformed span: %+v", b)
	}
	// A gauge has the same wire number as a log body. A collector
	// receiving metrics along with logs should not signal loss.
	gauge := &metrics.Metric{Name: "orders", Data: &metrics.Metric_Gauge{Gauge: &metrics.Gauge{}}}
	wire = otlpData(t, &metrics.MetricsData{ResourceMetrics: []*metrics.ResourceMetrics{{ScopeMetrics: []*metrics.ScopeMetrics{{Metrics: []*metrics.Metric{gauge}}}}}}, false)
	if b := DecodeOTLP(&tap.Record{Node: "api", Body: wire}, nil, time.Now()); b.Missed || len(b.Logs) != 0 || len(b.Spans) != 0 {
		t.Errorf("misclassified metric: %+v", b)
	}
}

// A few hundred KiB can describe tens of thousands of empty submessages.
// Check shape as well as byte size before building the protobuf object graph.
func TestOTLPExpansionBounds(t *testing.T) {
	s := otlpSpan()
	s.Events = make([]*trace.Span_Event, 65537)
	data := &trace.TracesData{ResourceSpans: []*trace.ResourceSpans{{ScopeSpans: []*trace.ScopeSpans{{Spans: []*trace.Span{s}}}}}}
	jsonBody := `{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"body":{"arrayValue":{"values":[` +
		strings.Repeat("{},", 65536) + `{}]}}}]}]}]}`
	for name, body := range map[string][]byte{
		"many events":          otlpData(t, data, true),
		"many log values":      []byte(jsonBody),
		"many empty resources": []byte(`{"resourceSpans":[` + strings.Repeat("{},", 65536) + `{}]}`),
	} {
		b := DecodeOTLP(&tap.Record{Node: "api", Body: body}, nil, time.Now())
		if !b.Missed || len(b.Spans)+len(b.Logs) != 0 {
			t.Errorf("%s was not bounded and reported", name)
		}
	}
	// A large opaque value is still a single field.
	s.Events = nil
	s.Attributes = append(s.Attributes, field("large", strings.Repeat("{,", 1<<19)))
	b := DecodeOTLP(&tap.Record{Node: "api", Body: otlpData(t, data, false)}, nil, time.Now())
	if b.Missed || len(b.Spans) != 1 || b.Spans[0].Span.Attributes["large"] != "…" {
		t.Fatal("lost large but shallow record")
	}
}

func TestOTLPBodyLimit(t *testing.T) {
	body := append([]byte("{}"), bytes.Repeat([]byte{' '}, tap.MaxBody)...)
	var compressed bytes.Buffer
	w := gzip.NewWriter(&compressed)
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{body, compressed.Bytes()} {
		if b := DecodeOTLP(&tap.Record{Node: "api", Body: raw}, nil, time.Now()); !b.Missed {
			t.Error("oversize request not reported")
		}
	}
}

func TestTelemetrySecretCanaries(t *testing.T) {
	const marker = "av-sensitive-marker"
	nested := func(key string, fields ...*common.KeyValue) *common.KeyValue {
		return &common.KeyValue{Key: key, Value: &common.AnyValue{Value: &common.AnyValue_KvlistValue{
			KvlistValue: &common.KeyValueList{Values: fields},
		}}}
	}
	s := otlpSpan()
	s.Name = "GET /checkout?redirect=" + marker
	s.Status = &trace.Status{Code: trace.Status_STATUS_CODE_ERROR, Message: "upstream https://example.test/return?code=" + marker + " rejected"}
	s.Attributes = []*common.KeyValue{
		field("url.full", "https://"+marker+":passwd@db/path?code="+marker),
		field("http.request.headers.X-Feature", marker),
		field("clientsecret", marker),
		field("db.query.parameters", marker),
		field("url.userinfo", marker),
		field("message", "POST https://db/path#"+marker),
		field("exception.message", "SELECT $$"+marker+"$$"),
		field("process.ar\x1b[0mgv.1", marker),
		field(" http.request.header.custom ", marker),
		nested("http.request", field("headers", marker), field("method", "GET")),
		nested("db", nested("query", field("text", marker))),
		nested("properties", nested("http.request", field("headers", marker)), field("url.full", "?code="+marker)),
	}
	if text, _ := logBody(&logs.LogRecord{Body: nested("", s.Attributes...).Value}); strings.Contains(text, marker) {
		t.Error("leaked a private value in a structured OTLP body")
	}
	data := &trace.TracesData{ResourceSpans: []*trace.ResourceSpans{{ScopeSpans: []*trace.ScopeSpans{{Spans: []*trace.Span{s}}}}}}
	routes := NewRoutes([]Route{{"net", "api", nil}, {"net", "database", []string{"db"}}})
	b := DecodeOTLP(&tap.Record{Node: "api", Body: otlpData(t, data, true)}, routes, time.Now())
	if len(b.Spans) != 1 {
		t.Fatal("missing span")
	}
	p := b.Spans[0].Span
	if !strings.Contains(p.Attributes["http.request"], "GET") {
		t.Error("discarded a safe sibling of a private value")
	}
	for k, v := range p.Attributes {
		if strings.Contains(v, marker) {
			t.Errorf("attribute %q leaked", k)
		}
	}
	if strings.Contains(p.Name, marker) || strings.Contains(p.Error, marker) || p.Peer != "database" {
		t.Errorf("leaked name=%t error=%t, peer %q", strings.Contains(p.Name, marker), strings.Contains(p.Error, marker), p.Peer)
	}
	for _, msg := range []string{
		"GET /callback?code=" + marker + " 403",
		"URL https://test/?sig=" + marker,
		"sql: INSERT INTO table VALUES($tag$" + marker + "$tag$)",
		"REPLACE INTO accounts VALUES ('" + marker + "')",
		"credential: auth=" + marker,
		"auth=" + marker,
		"clientsecret=" + marker,
		`argv="server" --region ` + marker,
		`process.command_args='worker' '` + marker + `'`,
		"process.command=worker " + marker,
	} {
		if text, _ := logBody(&logs.LogRecord{Body: field("", msg).Value}); strings.Contains(text, marker) {
			t.Errorf("leaked OTLP log %q", msg)
		}
		if err := readLogStream(t.Context(), strings.NewReader(msg+"\n"), logSource{}, func(l *fleetgrpc.AppLogLine) {
			if strings.Contains(l.Text, marker) {
				t.Errorf("leaked interactive log %q", msg)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOTLPMeasurementsSurviveAttributeLimits(t *testing.T) {
	routes := NewRoutes([]Route{{"net", "api", nil}, {"net", "db", []string{"db"}}})
	for _, large := range []bool{false, true} {
		s := otlpSpan()
		s.Attributes = nil
		count, size := 60, 1
		if large {
			count, size = 20, 1000
		}
		for i := range count {
			s.Attributes = append(s.Attributes, field(fmt.Sprintf("extra.%d", i), strings.Repeat("x", size)))
		}
		s.Attributes = append(s.Attributes, field("http.response.status_code", "503"), field("server.address", "db"), field("http.route", "/orders"), field("sampling.probability", "0.1"))
		data := &trace.TracesData{ResourceSpans: []*trace.ResourceSpans{{ScopeSpans: []*trace.ScopeSpans{{Spans: []*trace.Span{s}}}}}}
		b := DecodeOTLP(&tap.Record{Node: "api", Body: otlpData(t, data, false)}, routes, time.Now())
		if len(b.Spans) != 1 {
			t.Fatal("missing span")
		}
		p := b.Spans[0].Span
		n := 0
		for k, v := range p.Attributes {
			n += len(k) + len(v)
		}
		if p.Error != "HTTP 503" || p.Peer != "db" || !b.Sampled || p.Attributes["http.route"] != "/orders" || n > 16<<10 || len(p.Attributes) > 48 {
			t.Errorf("large=%t error=%q peer=%q sampled=%t route=%q len=%d size=%d", large, p.Error, p.Peer, b.Sampled, p.Attributes["http.route"], len(p.Attributes), n)
		}
	}
}

func TestOTLPExplicitErrorSurvivesEmptyDetail(t *testing.T) {
	s := &trace.Span{Status: &trace.Status{Code: trace.Status_STATUS_CODE_ERROR, Message: "\x1b[31m"}}
	if spanError(s, nil) == "" {
		t.Error("terminal formatting hid error status")
	}
	s.Status.Message = ""
	s.Events = []*trace.Span_Event{{Attributes: []*common.KeyValue{field("exception.message", "")}}}
	if spanError(s, nil) == "" {
		t.Error("an empty exception hid error status")
	}
}

func TestTraceStateSamplingThreshold(t *testing.T) {
	for state, want := range map[string]bool{
		"ot=th:0": false, "ot=th:000": false, "not=th:8": false,
		"ot=th:invalid": false, "ot=th:FFFFFFFF": false, "ot=th:fffffffffffffff": false,
		"ot=th:8": true, "other=v, ot=rv:123456789abcde;th:001, x=y": true,
	} {
		s := otlpSpan()
		s.TraceState = state
		d := decoder{}
		d.span(s)
		if d.Sampled != want {
			t.Errorf("tracestate %q: sampled=%v, want %v", state, d.Sampled, want)
		}
	}
}

func TestParentlessConsumerUsesScopedBroker(t *testing.T) {
	routes := NewRoutes([]Route{
		{"app", "worker", nil}, {"app", "broker", []string{"queue"}}, {"app", "proxy", []string{"10.0.0.4"}},
		{"other", "unrelated", []string{"queue", "remote"}},
	})
	for _, tc := range []struct {
		kind               trace.Span_SpanKind
		broker, peer, want string
	}{
		{trace.Span_SPAN_KIND_CONSUMER, "queue", "", "broker"},
		{trace.Span_SPAN_KIND_CONSUMER, "queue", "10.0.0.4", ""},
		{trace.Span_SPAN_KIND_CONSUMER, "remote", "", ""},
		{trace.Span_SPAN_KIND_SERVER, "queue", "", ""},
	} {
		s := otlpSpan()
		s.Kind, s.ParentSpanId = tc.kind, nil
		s.Attributes = []*common.KeyValue{field("server.address", tc.broker), field("network.peer.address", tc.peer)}
		d := decoder{node: "worker", routes: routes}
		d.span(s)
		if got := d.Spans[0].Caller; got != tc.want {
			t.Errorf("%+v: caller=%q", tc, got)
		}
	}
}

func TestHeaderlessExportWithMalformedFirstSpan(t *testing.T) {
	good := otlpSpan()
	for _, bad := range []*trace.Span{
		{TraceId: good.TraceId, SpanId: good.SpanId, Name: "missing clock"},
		{Name: "missing identity"},
		{TraceState: "other=state"},
	} {
		data := &trace.TracesData{ResourceSpans: []*trace.ResourceSpans{{ScopeSpans: []*trace.ScopeSpans{{Spans: []*trace.Span{bad, good}}}}}}
		b := DecodeOTLP(&tap.Record{Node: "api", Body: otlpData(t, data, false)}, nil, time.Now())
		if !b.Missed || len(b.Spans) != 1 || len(b.Logs) != 0 || b.Spans[0].Span.Name != good.Name {
			t.Errorf("first record %v led to %d traces, %d logs, missed=%v", bad, len(b.Spans), len(b.Logs), b.Missed)
		}
	}
}

func TestTelemetryEscapedAndFlattenedCredentials(t *testing.T) {
	const marker = "unlisted-canary"
	for _, msg := range []string{
		"GET //" + marker + ":pass@db/endpoint",
		`{"message":"GET https:\/\/` + marker + `:pass@db\/endpoint"}`,
		"failed to open user:" + marker + "@tcp(db:3306)/app",
		"PRAGMA key='" + marker + "'",
		"db.query.parameter.0=" + marker,
		"http.request.header.X-Custom=" + marker,
		`{"http":{"request":{"headers":{"X-Feature":"` + marker + `"}}},"level":"error"}`,
		`{"process":{"command":"` + marker + `","pid":123}}`,
		`{"db":{"statement":"` + marker + `","system":"postgres"}}`,
		`{"db":{"query":{"text":"` + marker + `"}}}`,
		`{"request": {
   "headers": {
      "X-Feature": "` + marker + `"
   }
}}`,
		"messaging.message.body=" + marker,
		"authz=" + marker,
		`{"password":
 "` + marker + `"}`,
		`{"\u0070ass\u0077ord":"` + marker + `"}`,
		`{"process.environment": {
   "PROFILE":"` + marker + `"
 }}`,
		`{"argv":
 [
   "worker", "text ] } with \"escaped quotes\"",
   "` + marker + `"
 ]}`,
		`{"http.request.headers": {"X-Example": [
   "` + marker + `"
 ]}}`,
		`{"argv": [
   "worker"
 ], "env": {
   "PROFILE": "` + marker + `"
 }}`,
		`{"argv": [`,
	} {
		body, _ := logBody(&logs.LogRecord{Body: field("", msg).Value})
		if strings.Contains(body, marker) || strings.Contains(telemetryText(msg), marker) {
			t.Errorf("log or error leaked %q", msg)
		}
		var last string
		if err := readLogStream(t.Context(), strings.NewReader(msg+"\nready\n"), logSource{}, func(line *fleetgrpc.AppLogLine) {
			last = line.Text
			if strings.Contains(line.Text, marker) {
				t.Errorf("container output leaked %q", msg)
			}
		}); err != nil {
			t.Fatal(err)
		}
		if last != "ready" {
			t.Errorf("masked unrelated line after %q", msg)
		}
	}
}
