package appview

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Shortened samples from real servers and clients. Feed each through
// Docker stderr and the plain, timestamped stream returned by Kubernetes.
func TestServiceLogLevels(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"postgres", []string{
			"2026-12-31 15:34:54.315 UTC [1] LOG:  database system is ready to accept connections",
			"2026-12-31 15:34:54.593 UTC [79] LOG:  no error encountered",
			"2026-12-31 15:34:54.593 UTC [79] WARNING:  slow connection",
			"2026-12-31 15:34:54.593 UTC [79] CONTEXT:  PL/pgSQL function inline_code_block line 1 at RAISE",
			"2026-12-31 15:34:54.596 UTC [79] ERROR:  duplicate key value violates unique constraint",
			"2026-12-31 15:34:54.596 UTC [79] DETAIL:  Key (id)=(7) already exists.",
			"2026-12-31 15:34:54.596 UTC [79] HINT:  Perhaps you meant to reference a different column.",
			"2026-12-31 15:34:54.596 UTC [79] STATEMENT:  INSERT INTO examples VALUES ('private');",
			"2026-12-31 15:34:54.633 UTC [86] FATAL:  database does not exist",
			"LOG:  checkpoint complete",
			"HINT:  check the error log",
		}, "info info warn warn error error error error error info info"},
		{"nginx", []string{
			"2026/12/31 15:34:54 [notice] 1#1: start worker processes",
			"2026/12/31 15:34:54 [error] 30#30: *3 connect() failed (111: Connection refused)",
			`127.0.0.1 - - [31/Dec/2026:15:34:54 +0000] "GET /error HTTP/1.1" 200 500 "-" "-"`,
			`127.0.0.1 - - [31/Dec/2026:15:34:54 +0000] "GET /warn HTTP/1.1" 404 154 "-" "-"`,
			`127.0.0.1 - - [31/Dec/2026:15:34:54 +0000] "GET /fail HTTP/1.1" 502 158 "-" "-"`,
		}, "info error info warn error"},
		{"redis", []string{
			"1:C 31 Dec 2026 15:34:53.769 # Warning: no config file specified",
			"1:M 31 Dec 2026 15:34:53.770 * Ready to accept connections tcp",
			"1:C 31 Dec 2026 16:04:16.295 # Fatal error, can't open config file '/tmp/missing.conf': No such file or directory",
			"*** FATAL CONFIG FILE ERROR (Redis 7.4.12) ***",
			"Reading the configuration file, at line 2",
			`>>> 'port "invalid"'`,
			"argument couldn't be parsed into an integer",
			"restarted",
		}, "warn info error error error error error info"},
		{"rabbitmq", []string{
			"2026-12-31 15:35:53.393099+00:00 [info] <0.872.0> accepting AMQP connection",
			"\x1b[38;5;160m2026-12-31 15:35:53.393226+00:00 [error] <0.872.0> closing AMQP connection\x1b[0m",
			"2026-12-31 15:35:53.393226+00:00 [notice] <0.872.0> log level changed",
		}, "info error info"},
		{"rabbitmq startup", []string{
			"BOOT FAILED",
			"===========",
			"Error during startup: {error,failed_to_prepare_configuration}",
			"{exit,terminating,[{application_controller,call,2,[]}]}",
			"Kernel pid terminated (application_controller) (application_start_failure)",
			"",
			"Crash dump is being written to: erl_crash.dump...",
		}, "error error error error error info error"},
		{"python", []string{
			"DEBUG:root:started",
			`127.0.0.1 - - [31/Dec/2026 15:40:22] "GET / HTTP/1.1" 200 -`,
			"WARNING:root:unknown order",
			`127.0.0.1 - - [31/Dec/2026 15:40:22] "GET /missing HTTP/1.1" 404 -`,
			"ERROR:root:could not load order",
			"Traceback (most recent call last):",
			`  File "app.py", line 13, in do_GET`,
			"    1/0",
			"    ~^~",
			"ZeroDivisionError: division by zero",
			`127.0.0.1 - - [31/Dec/2026 15:40:22] "GET /fail HTTP/1.1" 503 -`,
			"INFO:root:done",
		}, "debug info warn warn error error error error error error error info"},
		{"go", []string{
			"2026/12/31 15:40:32 starting listener",
			"I1231 15:40:32.107654    4400 app.go:12] no error",
			"W1231 15:40:32.107663    4400 app.go:13] slow db",
			"E1231 15:40:32.107665    4400 app.go:14] db offline",
			"2026/12/31 15:40:32 INFO error handler ready",
			"2026/12/31 15:40:32 WARN order missing",
			"2026/12/31 15:40:32 http: panic serving 127.0.0.1:60516: order service down",
			"goroutine 50 [running]:",
			"net/http.(*conn).serve.func1()",
			"\t/usr/local/go/src/net/http/server.go:1943 +0xd3",
			"created by net/http.(*Server).Serve in goroutine 8",
			"2026/12/31 15:40:32 listener stopped",
			"panic: service aborted",
			"",
			"goroutine 1 [running]:",
			"main.main()",
			"\t/tmp/app.go:34 +0x338",
		}, "info info warn error info warn error error error error error info error info error error error"},
		{"java", []string{
			"Dec 31, 2026 3:40:26 PM App lambda$main$0",
			"INFO: no error found",
			"WARNING: unknown order",
			"SEVERE: cannot process request",
			"java.lang.IllegalStateException: could not open order",
			"\tat App.fail(App.java:8)",
			"Caused by: java.lang.IllegalArgumentException: missing id",
			"\t... 12 more",
			"Dec 31, 2026 3:40:26 PM App lambda$main$0",
			`Exception in thread "main" java.lang.IllegalStateException: could not open order`,
		}, "info info warn error error error error error info error"},
		{"node", []string{
			"listening on loopback",
			"TypeError: order required",
			"    at Server.<anonymous> (/tmp/app.js:14:19)",
			"    at Server.emit (node:events:524:28)",
			"stopped cleanly",
			`{"level":20,"msg":"serving order"}`,
			`{"level":30,"msg":"no error found"}`,
			`{"level":40,"msg":"unknown order"}`,
			`{"level":50,"err":{"type":"TypeError"},"msg":"read order"}`,
		}, "info error error error info debug info warn error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var docker, kube bytes.Buffer
			for _, s := range tc.lines {
				record := "2026-12-31T15:40:00Z " + s + "\n"
				logFrame(&docker, 2, record)
				kube.WriteString(record)
			}
			checkLevels(t, &docker, logSource{multiplex: true}, tc.want, tc.lines...)
			checkLevels(t, &kube, logSource{kube: true}, tc.want, tc.lines...)
		})
	}
}

func logFrame(b *bytes.Buffer, stream byte, s string) {
	h := [8]byte{stream}
	binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
	b.Write(h[:])
	b.WriteString(s)
}

func checkLevels(t *testing.T, body *bytes.Buffer, source logSource, levels string, lines ...string) {
	t.Helper()
	want := strings.Fields(levels)
	i := 0
	err := readLogStream(t.Context(), body, source, func(l *fleetgrpc.AppLogLine) {
		if i >= len(want) {
			t.Fatalf("unexpected line %d", i)
		}
		if l.Level != want[i] {
			t.Errorf("line %d (kube=%t) %q: got %s, want %s", i+1, source.kube, l.Text, l.Level, want[i])
		}
		if i < len(lines) && l.Text != plainText(lines[i]) {
			t.Errorf("line %d (kube=%t): changed text to %q", i+1, source.kube, l.Text)
		}
		i++
	})
	if err != nil || i != len(want) {
		t.Errorf("got %d lines, %v, want %d", i, err, len(want))
	}
}

func TestLogContinuationScope(t *testing.T) {
	var body bytes.Buffer
	logFrame(&body, 2, "2026-01-01T01:00:00Z ERROR: failed\n")
	logFrame(&body, 1, "2026-01-01T01:00:00Z   alone\n")
	logFrame(&body, 2, "2026-01-01T01:00:00Z   detail\n")
	logFrame(&body, 2, "2026-01-01T01:00:01Z   different run\n")
	logFrame(&body, 1, "WARNING: slow\n\tat app.Main.run(Main.java:5)\nCaused by: java.lang.Exception: timeout\n")
	logFrame(&body, 2, "  unrelated\n")
	logFrame(&body, 1, "resumed\n    next\n")
	checkLevels(t, &body, logSource{multiplex: true, started: time.Date(2026, 1, 1, 1, 0, 1, 0, time.UTC)}, "error info error info warn warn warn info info info")
}

func TestLogLevelEvidence(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		// Uvicorn and pino-http both issue these request summaries at INFO.
		{`INFO:     127.0.0.1:52882 - "GET /error HTTP/1.1" 200 OK`, "info"},
		{`INFO:     127.0.0.1:52888 - "GET /notfound HTTP/1.1" 404 Not Found`, "warn"},
		{`INFO:     127.0.0.1:52892 - "GET /fail HTTP/1.1" 500 Internal Server Error`, "error"},
		{`{"level":30,"req":{"method":"GET"},"res":{"statusCode":404},"msg":"request completed"}`, "warn"},
		{`{"level":30,"req":{"method":"GET"},"res":{"statusCode":500},"msg":"request errored"}`, "error"},
		{`{"request":"GET / HTTP/2.0","status":"503"}`, "error"},
		{`GET /error 304 500 - 1 ms`, "info"},
		{`POST /orders 503 75 - 120 ms`, "error"},
		{`"PROPFIND / HTTP/2" 403 77`, "warn"},
		{`{"level":"INFO","status":500,"msg":"test code"}`, "info"},
		{`{"msg":"level=error","sub":{"level":50},"level":30}`, "info"},
		{`{"msg":"error opening file","severity":"WARNING"}`, "warn"},
		{`{"lvl":"trace","message":"panic in previous run"}`, "debug"},
		{`{"level":60,"msg":"exiting"}`, "error"},
		{`time=2026-01-02T03:04:05Z level=INFO msg="old error"`, "info"},
		{`time=2026-01-02T03:04:05Z level=ERROR msg="service stopped"`, "error"},
		{`time=2026-01-02T03:04:05Z level=INFO msg="received [error] from a test"`, "info"},
		{`time=2026-01-02T03:04:05Z level=ERROR msg="previous [info] entry"`, "error"},
		{`msg="new level=error"`, "info"},
		{`level=warn err="timeout"`, "warn"},
		{`{"level":50,"msg":"` + strings.Repeat("x", 1024), "error"},
		{`2026-02-03 07:26:16,591 [main] ERROR api.Handler - broken`, "error"},
		{`2026-02-03 07:26:16,591 - api - WARNING - timeout`, "warn"},
		{`[notice] 1#1: setting level=error`, "info"},
		{`no error found`, "info"},
		{`request sent to /api/error/500`, "info"},
		{`the last failed request was yesterday`, "info"},
		{`log saved to /tmp/error.log`, "info"},
		{`Unhandled exception: invalid request`, "error"},
		{`Uncaught TypeError: no such method`, "error"},
		{`Error [ERR_HTTP_HEADERS_SENT]: already sent`, "error"},
		{`Exception: offline`, "error"},
		{`panic: offline`, "error"},
		{`sh: line 0: locale: not found`, "error"},
	} {
		var state logLevels
		if got := state.level(tc.line); got != tc.want {
			t.Errorf("%q: got %s, want %s", tc.line, got, tc.want)
		}
	}
}

func TestPostgresInterleavedDiagnostics(t *testing.T) {
	var b bytes.Buffer
	for _, line := range []string{
		"[10] ERROR:  column does not exist",
		"[12] LOG:  checkpoint",
		"[10] HINT:  did you mean id?",
		"[11] DETAIL:  no earlier line for this pid",
		"[10] STATEMENT:  SELECT idd FROM t",
		"[10] LOG:  ready",
		"[10] DETAIL:  error rate 0",
	} {
		b.WriteString(line + "\n")
	}
	checkLevels(t, &b, logSource{}, "error info error info error info info")
}
