// A self-contained integration fixture. Two HTTP calls, one traced, one
// visible only in socket tables. Export OTLP/JSON with correlated log ids.
package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	switch os.Args[1] {
	case "api":
		for {
			time.Sleep(300 * time.Millisecond)
			if !get("http://db:8080") || !get("http://cache:8080") {
				continue
			}
			now := time.Now().UnixNano()
			fmt.Printf("order placed trace_id=%032x token=qa-console-secret\n", now)
			endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
			send(endpoint+"/v1/traces", fmt.Sprintf(`{"resourceSpans":[{"scopeSpans":[{"spans":[{
"traceId":"%032x","spanId":"%016x","name":"read order","kind":3,"startTimeUnixNano":"%d","endTimeUnixNano":"%d",
"attributes":[{"key":"server.address","value":{"stringValue":"db"}},{"key":"authorization","value":{"stringValue":"qa-trace-secret"}}]
}]}]}]}`, now, now, now-12_000_000, now))
			send(endpoint+"/v1/logs", fmt.Sprintf(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{
"traceId":"%032x","spanId":"%016x","timeUnixNano":"%d","severityNumber":13,"body":{"stringValue":"read order password=qa-log-secret"}
}]}]}]}`, now, now, now))
		}
	case "service":
		serve(":8080")
	case "native":
		serve("127.0.0.1:" + os.Args[2])
	case "collector":
		serve(":4318")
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
	srv := http.Server{Addr: addr, ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = io.Copy(io.Discard, r.Body)
			fmt.Println("received", r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "{}")
		}
	})}
	if err := srv.ListenAndServe(); err != nil {
		panic(err)
	}
}
