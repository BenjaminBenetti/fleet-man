package appview

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	common "go.opentelemetry.io/proto/otlp/common/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
)

var httpStatusKeys = []string{"http.response.status_code", "http.status_code"}
var samplingKeys = []string{"sampling.probability", "sampling.rate", "otel.sampling.probability"}

// A display limit must not make a failed request look successful or
// remove the only evidence of its destination. Reserve space for the
// fields used by measurements and trace filters before optional detail.
var measurementKeys = func() map[string]bool {
	keys := map[string]bool{"http.route": true, "rpc.grpc.status_code": true, "error.type": true}
	for _, group := range [][]string{peerKeys, callerKeys, httpStatusKeys, samplingKeys, deploymentKeys} {
		for _, key := range group {
			keys[key] = true
		}
	}
	return keys
}()

// IsMeasurementKey identifies fields to retain ahead of optional tags
// both when ingesting a span and when fitting it into an MCP response.
func IsMeasurementKey(key string) bool { return measurementKeys[key] }

func attributes(attrs []*common.KeyValue) map[string]string {
	if len(attrs) == 0 {
		return nil
	}
	out := make(map[string]string, min(len(attrs), 48))
	budget := 16 << 10
	for _, needed := range []bool{true, false} {
		for _, a := range attrs {
			if a == nil || a.Key == "" || len(a.Key) > 256 || IsMeasurementKey(a.Key) != needed {
				continue
			}
			key := display(a.Key)
			if _, ok := out[key]; ok {
				continue
			}
			value := valueText(a.Value, 0)
			budget -= len(key) + len(value)
			if budget < 0 {
				return out
			}
			out[key] = value
			if len(out) == 48 {
				return out
			}
		}
	}
	return out
}

func valueText(v *common.AnyValue, depth int) string {
	if depth > 5 {
		return "…"
	}
	switch x := v.GetValue().(type) {
	case *common.AnyValue_StringValue:
		if len(x.StringValue) > 4096 {
			return "…"
		}
		return display(x.StringValue)
	case *common.AnyValue_BoolValue:
		return strconv.FormatBool(x.BoolValue)
	case *common.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	case *common.AnyValue_DoubleValue:
		return strconv.FormatFloat(x.DoubleValue, 'g', -1, 64)
	case *common.AnyValue_BytesValue:
		// Use the same representation as OTLP/JSON for binary data.
		if len(x.BytesValue) > 4096 {
			return "…"
		}
		return display(base64.StdEncoding.EncodeToString(x.BytesValue))
	case *common.AnyValue_KvlistValue:
		m := make(map[string]string)
		for _, kv := range x.KvlistValue.GetValues() {
			if len(m) >= 32 {
				break
			}
			if kv != nil {
				m[display(kv.Key)] = valueText(kv.Value, depth+1)
			}
		}
		return structuredText(m)
	case *common.AnyValue_ArrayValue:
		var values []string
		for _, value := range x.ArrayValue.GetValues() {
			if len(values) >= 32 {
				break
			}
			values = append(values, valueText(value, depth+1))
		}
		return structuredText(values)
	}
	return ""
}

// The panel renders this JSON as text. Keep URL separators and SQL
// comparisons readable in structured values too.
func structuredText(value any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
	return display(strings.TrimSuffix(b.String(), "\n"))
}

func logBody(r *logs.LogRecord) (string, uint32) {
	v, ok := r.Body.GetValue().(*common.AnyValue_StringValue)
	if !ok {
		if r.Body == nil {
			return display(r.EventName), 0
		}
		return valueText(r.Body, 0), 0
	}
	text := v.StringValue
	var cut int
	if end := maxLogChars * utf8.UTFMax; len(text) > end {
		// Don't count a rune crossing the byte limit in both halves.
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		cut = utf8.RuneCountInString(text[end:])
		text = text[:end]
	}
	text, omitted := limitLog(plainText(text))
	return strings.Clone(text), uint32(cut + omitted)
}

func spanError(s *trace.Span, a map[string]string) string {
	failed := s.Status.GetCode() == trace.Status_STATUS_CODE_ERROR
	if failed && s.Status.Message != "" {
		if msg := display(s.Status.Message); strings.TrimSpace(msg) != "" {
			return msg
		}
	}
	for _, key := range httpStatusKeys {
		if code, _ := strconv.Atoi(a[key]); code >= 500 || code >= 400 && (failed || s.Kind == trace.Span_SPAN_KIND_CLIENT) {
			return "HTTP " + strconv.Itoa(code)
		}
	}
	if val := a["rpc.grpc.status_code"]; val != "" && val != "0" {
		return "gRPC " + val
	}
	if !failed {
		return ""
	}
	if a["error.type"] != "" {
		return a["error.type"]
	}
	for _, e := range s.Events {
		for _, kv := range e.GetAttributes() {
			if kv.GetKey() == "exception.message" {
				if message := valueText(kv.Value, 0); strings.TrimSpace(message) != "" {
					return message
				}
			}
		}
	}
	return "Error"
}

func sampledAttributes(a map[string]string) bool {
	for _, k := range samplingKeys {
		if v, err := strconv.ParseFloat(a[k], 64); err == nil && v >= 0 && v < 1 {
			return true
		}
	}
	return false
}
