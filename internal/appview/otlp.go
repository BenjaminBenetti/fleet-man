package appview

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	resource "go.opentelemetry.io/proto/otlp/resource/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// ObservedSpan keeps the original clock until all parts of a trace arrive.
// A server span arriving first need not be the root of the trace.
type ObservedSpan struct {
	TraceID, Caller string
	Start, End      int64 // Unix nanoseconds
	Span            *fleetgrpc.AppSpan
}

// Batch is the only form retained by the daemon. OTLP transport headers,
// raw exports and decoder errors are outside the log and span model.
type Batch struct {
	Spans           []ObservedSpan
	Logs            []*fleetgrpc.AppLogLine
	Sampled, Missed bool
}

type decoder struct {
	Batch
	node   string
	routes *Routes
	now    time.Time
	labels []*common.KeyValue
}

var errInvalidExport = errors.New("invalid telemetry")

// DecodeOTLP runs in fleetd. Use the scoped transport identity, never a
// service.name or container.id asserted by the sender.
func DecodeOTLP(r *tap.Record, routes *Routes, now time.Time) Batch {
	d := decoder{node: r.Node, routes: routes, now: now}
	if r.Signal == "metrics" || r.Node == "" {
		return Batch{}
	}
	b := r.Body
	if len(b) > tap.MaxBody {
		return Batch{Missed: true}
	}
	if bytes.HasPrefix(b, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return Batch{Missed: true}
		}
		b, err = io.ReadAll(io.LimitReader(z, tap.MaxBody+1))
		_ = z.Close()
		if err != nil || len(b) > tap.MaxBody {
			return Batch{Missed: true}
		}
	}
	var err error
	// A protobuf resource of length 123 also starts with a newline and
	// an opening brace. Do not strip the field tag before sniffing.
	if len(b) > 0 && (b[0] == '{' || bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) && json.Valid(b)) {
		err = d.json(b)
	} else {
		err = d.binary(b, r.Signal)
	}
	d.Missed = d.Missed || r.Missed || err != nil
	return d.Batch
}

// Each Export*ServiceRequest contains repeated resources (1), scopes (2)
// and records (2). Walk the envelopes without allocating all the discarded
// metadata or an entire decoded batch of potentially very large spans.
func records(b []byte, onResource func([]byte), fn func([]byte) error) error {
	return messages(b, 1, func(group []byte) error {
		if onResource != nil {
			onResource(group)
		}
		return messages(group, 2, func(scope []byte) error {
			return messages(scope, 2, fn)
		})
	})
}

func messages(b []byte, field protowire.Number, fn func([]byte) error) error {
	for len(b) > 0 {
		n, t, l := protowire.ConsumeField(b)
		if l < 0 {
			return errInvalidExport
		}
		if n == field {
			if t != protowire.BytesType {
				return errInvalidExport
			}
			_, _, k := protowire.ConsumeTag(b)
			body, m := protowire.ConsumeBytes(b[k:l])
			if m < 0 {
				return errInvalidExport
			}
			if err := fn(body); err != nil {
				return err
			}
		}
		b = b[l:]
	}
	return nil
}

// These labels describe deployments, never transport identity. Keep only
// the short scalar values used for version and replica comparisons.
var deploymentKeys = []string{"service.version", "service.instance.id", "k8s.pod.name", "k8s.pod.uid", "k8s.replicaset.name"}

func deploymentLabels(b []byte, asJSON bool) []*common.KeyValue {
	if len(b) == 0 || len(b) > 64<<10 {
		return nil
	}
	var r resource.Resource
	if asJSON {
		if (protojson.UnmarshalOptions{DiscardUnknown: true, RecursionLimit: 32}).Unmarshal(b, &r) != nil {
			return nil
		}
	} else if decodeRecord(b, &r) != nil {
		return nil
	}
	var labels []*common.KeyValue
	for _, key := range deploymentKeys {
		for _, a := range r.Attributes {
			if a.GetKey() == key {
				if v := a.GetValue().GetStringValue(); v != "" && len(v) <= 128 {
					labels = append(labels, a)
				}
				break
			}
		}
	}
	return labels
}

func (d *decoder) traceResource(group []byte) {
	// The resource field may follow the scopes on the wire.
	d.labels = nil
	_ = messages(group, 1, func(b []byte) error {
		d.labels = deploymentLabels(b, false)
		return io.EOF
	})
}

// Header compression state is unavailable on a connection joined midway.
// Span clocks, log timestamps and severity numbers have distinct wire
// types. A log without any of them can still have a body or event name.
func signalOf(b []byte) (string, bool) {
	var hasName, metric, log bool
	for len(b) > 0 {
		n, t, l := protowire.ConsumeTag(b)
		if l < 0 {
			return "", false
		}
		b = b[l:]
		if (n == 1 || n == 11) && t == protowire.Fixed64Type || n == 2 && t == protowire.VarintType {
			return "logs", true
		}
		if (n == 7 || n == 8) && t == protowire.Fixed64Type {
			return "traces", true
		}
		if t == protowire.BytesType {
			switch n {
			case 1:
				hasName = true
			case 3, 6, 12:
				log = true
			case 5, 9, 10:
				log, metric = true, true
			case 7, 11:
				metric = true
			}
		}
		l = protowire.ConsumeFieldValue(n, t, b)
		if l < 0 {
			return "", false
		}
		b = b[l:]
	}
	if hasName && metric {
		return "metrics", false
	}
	if !hasName && log {
		return "logs", false
	}
	return "", false
}

func (d *decoder) binary(b []byte, signal string) error {
	if signal == "" {
		// A damaged first span can resemble a gauge or a log. Prefer
		// a definite wire type anywhere in this request over that guess.
		// Normally the first record suffices. The decode pass below
		// reports envelope errors and counts every record against the cap.
		left := maxRecords
		_ = records(b, nil, func(item []byte) error {
			guess, definite := signalOf(item)
			if definite || signal == "" {
				signal = guess
			}
			left--
			if definite || left == 0 {
				return io.EOF
			}
			return nil
		})
	}
	count := 0
	var onResource func([]byte)
	if signal == "traces" {
		onResource = d.traceResource
	}
	return records(b, onResource, func(item []byte) error {
		count++
		if count > maxRecords {
			return errInvalidExport
		}
		switch signal {
		case "traces":
			var span trace.Span
			if decodeRecord(item, &span) != nil {
				d.Missed = true
				return nil // The next record has its own length prefix.
			}
			d.span(&span)
		case "logs":
			var record logs.LogRecord
			if decodeRecord(item, &record) != nil {
				d.Missed = true
				return nil
			}
			d.log(&record)
		case "metrics":
			// Deliberately outside the application view.
		default:
			d.Missed = true
		}
		return nil
	})
}

// OTLP/JSON ids are hex, whereas protojson interprets bytes as base64.
// Convert only the record's actual ID fields, never strings in attributes.
func jsonRecord(data []byte, message proto.Message) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return errInvalidExport
	}
	delete(fields, "links") // trace links aren't part of the displayed span
	for _, k := range []string{"traceId", "spanId", "parentSpanId", "trace_id", "span_id", "parent_span_id"} {
		if raw, ok := fields[k]; ok {
			var s string
			if json.Unmarshal(raw, &s) != nil {
				return errInvalidExport
			}
			id, err := hex.DecodeString(s)
			if err != nil {
				return errInvalidExport
			}
			fields[k], _ = json.Marshal(id)
		}
	}
	data, _ = json.Marshal(fields)
	return (protojson.UnmarshalOptions{DiscardUnknown: true, RecursionLimit: 32}).Unmarshal(data, message)
}

func (d *decoder) json(b []byte) error {
	var envelope struct {
		ResourceSpans []struct {
			Resource   json.RawMessage
			ScopeSpans []struct{ Spans []json.RawMessage }
		}
		ResourceLogs []struct {
			ScopeLogs []struct{ LogRecords []json.RawMessage }
		}
	}
	if !boundedJSON(b) || json.Unmarshal(b, &envelope) != nil {
		return errInvalidExport
	}
	count := 0
	for _, group := range envelope.ResourceSpans {
		d.labels = deploymentLabels(group.Resource, true)
		for _, scope := range group.ScopeSpans {
			for _, raw := range scope.Spans {
				count++
				if count > maxRecords {
					return errInvalidExport
				}
				var span trace.Span
				if jsonRecord(raw, &span) != nil {
					d.Missed = true
					continue
				}
				d.span(&span)
			}
		}
	}
	for _, resource := range envelope.ResourceLogs {
		for _, scope := range resource.ScopeLogs {
			for _, raw := range scope.LogRecords {
				count++
				if count > maxRecords {
					return errInvalidExport
				}
				var record logs.LogRecord
				if jsonRecord(raw, &record) != nil {
					d.Missed = true
					continue
				}
				d.log(&record)
			}
		}
	}
	return nil
}

func otlpID(raw []byte, size int) string {
	if len(raw) == size && len(bytes.Trim(raw, "\x00")) != 0 {
		return hex.EncodeToString(raw)
	}
	return ""
}

func (d *decoder) span(s *trace.Span) {
	id, traceID := otlpID(s.SpanId, 8), otlpID(s.TraceId, 16)
	if id == "" || traceID == "" || s.StartTimeUnixNano == 0 || s.EndTimeUnixNano < s.StartTimeUnixNano || s.EndTimeUnixNano > math.MaxInt64 {
		d.Missed = true
		return
	}
	kind := "internal"
	switch s.Kind {
	case trace.Span_SPAN_KIND_SERVER:
		kind = "server"
	case trace.Span_SPAN_KIND_CLIENT:
		kind = "client"
	case trace.Span_SPAN_KIND_PRODUCER:
		kind = "producer"
	case trace.Span_SPAN_KIND_CONSUMER:
		kind = "consumer"
	}
	span := &fleetgrpc.AppSpan{
		Id: id, Parent: otlpID(s.ParentSpanId, 8), Node: d.node, Name: telemetryText(s.Name),
		Kind: kind, Duration: float64(s.EndTimeUnixNano-s.StartTimeUnixNano) / 1e6,
		// Explicit span values take precedence over resource defaults.
		Attributes: attributes(append(s.Attributes, d.labels...)),
	}
	span.Error = spanError(s, span.Attributes)
	// The sampled trace flag alone is also set by an always-on SDK.
	d.Sampled = d.Sampled || sampledTraceState(s.TraceState) || sampledAttributes(span.Attributes)
	item := ObservedSpan{TraceID: traceID, Start: int64(s.StartTimeUnixNano), End: int64(s.EndTimeUnixNano), Span: span}
	switch kind {
	case "client", "producer":
		span.Peer = d.routes.peer(d.node, span.Attributes)
	case "server", "consumer":
		item.Caller = d.routes.caller(d.node, kind, span.Attributes)
	}
	d.Spans = append(d.Spans, item)
}

// The OpenTelemetry rejection threshold can appear anywhere in the ot
// member. Zero means every trace is kept.
// https://opentelemetry.io/docs/specs/otel/trace/tracestate-handling/
func sampledTraceState(state string) bool {
	for member := range strings.SplitSeq(state, ",") {
		value, ok := strings.CutPrefix(strings.TrimSpace(member), "ot=")
		if !ok {
			continue
		}
		for field := range strings.SplitSeq(value, ";") {
			if th, ok := strings.CutPrefix(field, "th:"); ok {
				return len(th) <= 14 && strings.Trim(th, "0123456789abcdef") == "" && strings.Trim(th, "0") != ""
			}
		}
	}
	return false
}

func (d *decoder) log(r *logs.LogRecord) {
	stamp := r.TimeUnixNano
	if stamp == 0 {
		stamp = r.ObservedTimeUnixNano
	}
	ms := d.now.UnixMilli()
	if stamp > 0 && stamp <= math.MaxInt64 {
		ms = int64(stamp / 1e6)
	}
	level := "debug"
	switch {
	case r.SeverityNumber >= 17:
		level = "error"
	case r.SeverityNumber >= 13:
		level = "warn"
	case r.SeverityNumber >= 9:
		level = "info"
	case r.SeverityNumber == 0:
		level = (&logLevels{}).level(r.SeverityText)
	}
	text, cut := logBody(r)
	id := otlpID(r.TraceId, 16)
	if id == "" {
		id = logTraceID(text)
	}
	d.Logs = append(d.Logs, &fleetgrpc.AppLogLine{
		Time: ms, Node: d.node, Level: level, Text: text, Cut: cut, TraceId: id,
	})
}
