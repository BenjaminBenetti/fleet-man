package appview

import (
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	resource "go.opentelemetry.io/proto/otlp/resource/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestDeploymentLabels(t *testing.T) {
	labels := &resource.Resource{Attributes: []*common.KeyValue{
		field("service.version", "1.0"), field("service.instance.id", "api-2"), field("k8s.pod.name", "api-a"),
		field("service.name", "wrong"), field("process.command_args", "other"), field("container.id", "different"),
	}}
	first, second := otlpSpan(), otlpSpan()
	first.Attributes = []*common.KeyValue{field("service.version", "2.0")}
	second.Attributes = nil
	second.SpanId[0]++
	scope := func(s *trace.Span) *trace.ScopeSpans { return &trace.ScopeSpans{Spans: []*trace.Span{s}} }
	binary := otlpData(t, &trace.TracesData{ResourceSpans: []*trace.ResourceSpans{
		{Resource: labels, ScopeSpans: []*trace.ScopeSpans{scope(first)}},
		{ScopeSpans: []*trace.ScopeSpans{scope(second)}},
	}}, false)
	// In protobuf, fields of the containing ResourceSpans can arrive in
	// either order. A missing resource starts with no inherited labels.
	wrap := func(n protowire.Number, m proto.Message) []byte {
		return protowire.AppendBytes(protowire.AppendTag(nil, n, protowire.BytesType), otlpData(t, m, false))
	}
	firstGroup := append(wrap(2, scope(first)), wrap(1, labels)...)
	reversed := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), firstGroup)
	reversed = protowire.AppendBytes(protowire.AppendTag(reversed, 1, protowire.BytesType), wrap(2, scope(second)))
	const jsonInput = `{"resourceSpans":[{"resource":{"attributes":[
		{"key":"service.version","value":{"stringValue":"1.0"}},
		{"key":"service.instance.id","value":{"stringValue":"api-2"}},
		{"key":"k8s.pod.name","value":{"stringValue":"api-a"}},
		{"key":"service.name","value":{"stringValue":"wrong"}}
	]},"scopeSpans":[{"spans":[{"traceId":"0123456789abcdef0123456789abcdef","spanId":"1111111111111111",
		"startTimeUnixNano":"100","endTimeUnixNano":"200","attributes":[{"key":"service.version","value":{"stringValue":"2.0"}}]}]}]},
	{"scopeSpans":[{"spans":[{"traceId":"0123456789abcdef0123456789abcdef","spanId":"2222222222222222",
	"startTimeUnixNano":"300","endTimeUnixNano":"400"}]}]}]}`
	for name, body := range map[string][]byte{"binary": binary, "reversed": reversed, "json": []byte(jsonInput)} {
		t.Run(name, func(t *testing.T) {
			b := DecodeOTLP(&tap.Record{Node: "api", Body: body}, nil, time.Now())
			if b.Missed || len(b.Spans) != 2 {
				t.Fatal(b)
			}
			s := b.Spans[0].Span
			a := s.Attributes
			if s.Node != "api" || len(a) != 3 || a["service.instance.id"] != "api-2" || a["service.version"] != "2.0" || a["k8s.pod.name"] != "api-a" {
				t.Fatal(s)
			}
			if len(b.Spans[1].Span.Attributes) != 0 {
				t.Fatal(b.Spans[1].Span)
			}
		})
	}
}
