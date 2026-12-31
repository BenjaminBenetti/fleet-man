// A self-contained integration fixture. Two HTTP calls, one traced, one
// visible only in socket tables. Export OTLP/JSON with correlated log ids.
package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	switch os.Args[1] {
	case "api":
		// Two instances can have identical project, container and service
		// names. Identify their exports independently of that metadata.
		sender := ""
		if len(os.Args) > 2 {
			sender = " " + os.Args[2]
		}
		for {
			time.Sleep(300 * time.Millisecond)
			if !get("http://db:8080") || !get("http://cache:8080") {
				continue
			}
			now := time.Now().UnixNano()
			fmt.Printf("order placed%s trace_id=%032x token=qa-console-secret\n", sender, now)
			endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
			send(endpoint+"/v1/traces", fmt.Sprintf(`{"resourceSpans":[{"scopeSpans":[{"spans":[{
"traceId":"%032x","spanId":"%016x","name":"read order%s","kind":3,"startTimeUnixNano":"%d","endTimeUnixNano":"%d",
"attributes":[
{"key":"server.address","value":{"stringValue":"db"}},
{"key":"authorization","value":{"stringValue":"qa-trace-secret"}},
{"key":"password","value":{"stringValue":"qa-span-secret"}},
{"key":"process.env.REGION","value":{"stringValue":"qa-trace-secret"}},
{"key":"http.request","value":{"kvlistValue":{"values":[{"key":"headers","value":{"stringValue":"qa-app-header-secret"}}]}}},
{"key":"url.full","value":{"stringValue":"http://tester:qa-url-secret@db:8080/Orders?id=123&token=AbC#total"}},
{"key":"db.statement","value":{"stringValue":"SELECT * FROM users WHERE password = 'qa-sql-secret' AND id = 123"}}]
}]}]}]}`, now, now, sender, now-12_000_000, now))
			send(endpoint+"/v1/logs", fmt.Sprintf(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{
"traceId":"%032x","spanId":"%016x","timeUnixNano":"%d","severityNumber":13,"body":{"stringValue":"read order%s password=qa-log-secret"}
}]}]}]}`, now, now, now, sender))
		}
	case "compare":
		// A single batch with known counts, independent of the recurring
		// read-order traffic and of when the collector attached.
		var spans []string
		for i := range 20 {
			region, cached, code, ms := "US", true, 1, 12
			switch i % 4 {
			case 0:
				region, code = "EU", 2
			case 1:
				cached, ms = false, 730
			case 2:
				region = "APAC"
			}
			start := time.Now().Add(-time.Second)
			spans = append(spans, fmt.Sprintf(`{"traceId":"%032x","spanId":"%016x","name":"POST /checkout","kind":2,
"startTimeUnixNano":"%d","endTimeUnixNano":"%d","status":{"code":%d},
"attributes":[{"key":"region","value":{"stringValue":%q}},{"key":"cache.hit","value":{"boolValue":%t}}]}`,
				i+1, i+1, start.UnixNano(), start.Add(time.Duration(ms)*time.Millisecond).UnixNano(), code, region, cached))
		}
		send(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")+"/v1/traces",
			`{"resourceSpans":[{"scopeSpans":[{"spans":[`+strings.Join(spans, ",")+`]}]}]}`)
	case "service":
		serve(":8080")
	case "native":
		serve("127.0.0.1:" + os.Args[2])
	case "collector":
		serve(":4318")
	case "resolve":
		ips, err := net.LookupHost("receiver")
		if err != nil || len(ips) != 1 {
			panic("expected a single receiver address")
		}
		fmt.Println(ips[0])
	case "cached":
		uri := "http://" + net.JoinHostPort(os.Args[2], "4318") + "/v1/traces"
		r, err := client.Post(uri, "application/json", strings.NewReader(`{"resourceSpans":[]}`))
		if err != nil {
			panic(err)
		}
		r.Body.Close()
		if r.Header.Get("X-Test-Receiver") != "collector" {
			panic("cached address did not reach the real collector")
		}
	}
}

var client = http.Client{Timeout: time.Second}

func get(uri string) bool {
	resp, err := client.Get(uri)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func send(uri, body string) {
	resp, err := client.Post(uri, "application/json", strings.NewReader(body))
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
}

func serve(addr string) {
	// The bridge can connect before docker exec delivers its first bytes.
	// Give it the same deadline as checkApplicationPort on a busy runner.
	srv := http.Server{Addr: addr, ReadHeaderTimeout: 15 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = io.Copy(io.Discard, r.Body)
			fmt.Println("received", r.URL.Path)
			w.Header().Set("X-Test-Receiver", "collector")
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "{}")
		}
	})}
	if err := srv.ListenAndServe(); err != nil {
		panic(err)
	}
}
