package appview

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	common "go.opentelemetry.io/proto/otlp/common/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
)

// SQL, raw headers, query parameters and commands can hold credentials
// without any helpful key name. Never rely on free-text masking for them.
func privateAttribute(key string) bool {
	if hasSecretHint(key) && secretName(key) {
		return true
	}
	key = strings.ToLower(key)
	switch key {
	case "authorization", "auth", "db.statement", "db.query.text", "db.query.parameter", "db.query.parameters",
		"db.connection_string", "db.redis.args", "db.mongodb.command",
		"url.query", "url.fragment", "url.user", "url.userinfo", "url.password", "http.query",
		"http.request.body", "http.response.body", "http.request.header", "http.response.header",
		"http.request.headers", "http.response.headers", "messaging.message.body", "exception.stacktrace":
		return true
	}
	if processValues(key) {
		return true
	}
	for _, prefix := range []string{"db.query.parameter.", "db.query.parameters.", "http.request.header.", "http.response.header.",
		"http.request.headers.", "http.response.headers.",
		"rpc.grpc.request.metadata.", "rpc.grpc.response.metadata.", "otel.exporter."} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// Some exporters flatten an argument array or environment into indexed
// or dotted fields. Treat them like the original array or object.
func processValues(key string) bool {
	if key == "process.command" {
		return true
	}
	key = strings.TrimPrefix(key, "process.")
	if i := strings.IndexAny(key, ".["); i >= 0 {
		key = key[:i]
	}
	switch key {
	case "env", "environment", "argv", "command_args", "command_line":
		return true
	}
	return false
}

var (
	sqlLiteral = regexp.MustCompile("(?is)\\b(select|insert|update|delete|alter|create|exec|execute|call|replace\\s+into|merge\\s+into|grant|copy|pragma)\\b.*(?:['`\"]|\\$[a-z_0-9]*\\$)")
	urlParams  = regexp.MustCompile(`(/[^\s?#"'<>]*)[?#][^\s"'<>]*`)
	urlUser    = regexp.MustCompile(`(\\?/\\?/)[^\s/"'<>@]*@`)
	mysqlUser  = regexp.MustCompile(`(?i)[^\s:/@"'<>]*:[^\s"'<>]*@(tcp|unix)\(`)
)

// Apply the same policy to span names, errors, OTLP and interactive
// logs. Even unnamed fields can contain SQL literals, signed URLs or
// credentials in the username position. Keep the host for peer lookup.
func maskDetails(text string) string {
	if strings.ContainsAny(text, "'`\"$") && sqlLiteral.MatchString(text) {
		return hidden
	}
	if strings.Contains(text, "/") {
		if strings.ContainsAny(text, "?#") {
			text = urlParams.ReplaceAllString(text, "$1")
		}
	}
	if strings.Contains(text, "@") {
		text = urlUser.ReplaceAllString(text, "$1")
		text = mysqlUser.ReplaceAllString(text, hidden+"@$1(")
	}
	return text
}

func telemetryText(s string) string {
	if len(s) > 8192 {
		s = s[:8192]
	}
	return shortText(maskDetails(maskText(s)))
}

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
			key := telemetryText(a.Key)
			if _, ok := out[key]; ok {
				continue
			}
			value := attributeValue(a, "", 0)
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

func attributeValue(a *common.KeyValue, parent string, depth int) string {
	if len(a.Key) > 256 {
		return hidden
	}
	key := strings.TrimSpace(plainText(fieldName(a.Key)))
	if privateAttribute(key) {
		return hidden
	}
	if parent != "" {
		// An exporter can put http.request.headers in a nested object.
		// Apply the same policy to the leaf and its qualified name.
		key = parent + "." + key
		if privateAttribute(key) {
			return hidden
		}
	}
	s := valueText(a.Value, key, depth)
	switch strings.ToLower(key) {
	case "http.url", "url.full", "http.target", "http.route", "url.original":
		if i := strings.IndexAny(s, "?#"); i >= 0 {
			s = s[:i]
		}
	}
	return s
}

// Mask nested keys before formatting structured log bodies. Byte strings
// are opaque, and never displayed as a recoverable base64 secret.
func valueText(v *common.AnyValue, key string, depth int) string {
	if depth > 5 {
		return "…"
	}
	switch x := v.GetValue().(type) {
	case *common.AnyValue_StringValue:
		// Opaque payloads and oversized attribute values should neither
		// pin the original allocation nor dominate masking work.
		if len(x.StringValue) > 4096 {
			return "…"
		}
		return telemetryText(x.StringValue)
	case *common.AnyValue_BoolValue:
		return strconv.FormatBool(x.BoolValue)
	case *common.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	case *common.AnyValue_DoubleValue:
		return strconv.FormatFloat(x.DoubleValue, 'g', -1, 64)
	case *common.AnyValue_BytesValue:
		return hidden
	case *common.AnyValue_KvlistValue:
		// An arbitrary wrapper such as "properties" must not change
		// which OTLP fields are private inside it.
		switch root, _, _ := strings.Cut(strings.ToLower(key), "."); root {
		case "db", "http", "url", "process", "rpc", "messaging", "exception", "otel":
		default:
			key = ""
		}
		m := make(map[string]string)
		for _, kv := range x.KvlistValue.GetValues() {
			if len(m) >= 32 {
				break
			}
			if kv != nil {
				m[telemetryText(kv.Key)] = attributeValue(kv, key, depth+1)
			}
		}
		b, _ := json.Marshal(m)
		return display(string(b))
	case *common.AnyValue_ArrayValue:
		var values []string
		for _, value := range x.ArrayValue.GetValues() {
			if len(values) >= 32 {
				break
			}
			values = append(values, valueText(value, key, depth+1))
		}
		b, _ := json.Marshal(values)
		return display(string(b))
	}
	return ""
}

func logBody(r *logs.LogRecord) (string, uint32) {
	v, ok := r.Body.GetValue().(*common.AnyValue_StringValue)
	if !ok {
		if r.Body == nil {
			return telemetryText(r.EventName), 0
		}
		return valueText(r.Body, "", 0), 0
	}
	text := v.StringValue
	var cut int
	if n := maxLogChars * utf8.UTFMax; len(text) > n {
		// A partial rune on each side of the byte limit would be
		// counted repeatedly as invalid UTF-8.
		for n > 0 && !utf8.RuneStart(text[n]) {
			n--
		}
		cut = utf8.RuneCountInString(text[n:])
		text = text[:n]
	}
	text = maskDetails(maskText(text))
	if n := utf8.RuneCountInString(text); n > maxLogChars {
		cut += n - maxLogChars
		i := 0
		for range maxLogChars {
			_, width := utf8.DecodeRuneInString(text[i:])
			i += width
		}
		text = text[:i]
	}
	return strings.Clone(text), uint32(cut)
}

func spanError(s *trace.Span, a map[string]string) string {
	failed := s.Status.GetCode() == trace.Status_STATUS_CODE_ERROR
	if failed && s.Status.Message != "" {
		if msg := telemetryText(s.Status.Message); strings.TrimSpace(msg) != "" {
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
				if message := attributeValue(kv, "", 0); strings.TrimSpace(message) != "" {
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
