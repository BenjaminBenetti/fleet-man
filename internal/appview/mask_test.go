package appview

import (
	"strings"
	"testing"
)

func TestMaskText(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"postgres://shop:hunter2@postgres:5432/shop?x=1", "postgres://shop:…@postgres:5432/shop?x=1"},
		{"redis://:hunter2@redis:6379", "redis://:…@redis:6379"},
		{"https://token@host/path", "https://…@host/path"},
		{"postgres://shop:p@ss/w0rd@db:5432/shop", "postgres://shop:…@db:5432/shop"},
		{"Authorization: Bearer abcdefgh.ijkl-12", "Authorization: …"},
		{"x-authorization: Token abc123\nnext", "x-authorization: …\nnext"},
		{"curl -H 'Authorization: Token abc123' http://api/x", "curl -H 'Authorization: …' http://api/x"},
		{"sent Bearer abcdefgh", "sent Bearer …"},
		{"Cookie: a=1; sessionid=xyz987; b=2", "Cookie: …"},
		{`{"cookie":"a=1; sid=9","id":4}`, `{"cookie":"…","id":4}`},
		{`body "{\"user\":\"ben\",\"password\":\"hunter2\"}"`, `body "{\"user\":\"ben\",\"password\":\"…\"}"`},
		{`body "{\"password\":\"hun\\\"ter2\"}"`, `body "{\"password\":\"…\"}"`},
		{`{"Authorization":["Token first","Token second"],"id":4}`, `{"Authorization":"…","id":4}`},
		{`{"secret":{"value":"abc"},"id":4}`, `{"secret":"…","id":4}`},
		{`{"http":{"request":{"headers":{"X-Custom":"abc"},"method":"GET"}},"status":503}`, `{"http":{"request":{"headers":"…","method":"GET"}},"status":503}`},
		{`{"password": "hun\"ter2", "id": 4}`, `{"password": "…", "id": 4}`},
		{`{"token": "abc def", "id": 4}`, `{"token": "…", "id": 4}`},
		{`access_token="abc", ip="1.2.3.4"`, `access_token="…", ip="1.2.3.4"`},
		{"DB_PASS=hunter2 up", "DB_PASS=… up"},
		{"pass=1234 up", "pass=… up"},
		{"mysqldump --user root --password hunter2 shop", "mysqldump --user root --password … shop"},
		{"redis-server --requirepass hunter2", "redis-server --requirepass …"},
		{"login --token=abc123 --verbose", "login --token=… --verbose"},
		{"CREATE ROLE shop WITH PASSWORD 'hunter2'", "CREATE ROLE shop WITH PASSWORD '…'"},
		{"GET /f?X-Amz-Signature=ab12cd&x=1", "GET /f?X-Amz-Signature=…&x=1"},
		{"encryption_key=abc SECRET_KEY_BASE=def", "encryption_key=… SECRET_KEY_BASE=…"},
		{"apiKey=abc AWS_SECRET_ACCESS_KEY=def clientSecret:xyz", "apiKey=… AWS_SECRET_ACCESS_KEY=… clientSecret:…"},
		{"using npm_" + strings.Repeat("a1", 18), "using …"},
		{"post https://hooks.slack.com/services/T000/B000/abcDEF", "post https://hooks.slack.com/services/…"},
		{"otp=123456 cvv=123", "otp=… cvv=…"},
		{"GET /reset?token=supersecret", "GET /reset?token=…"},
		{"password=hunter2 rejected by db", "password=… rejected by db"},
		{"login password=hunter2 user=ben", "login password=… user=ben"},
		{"?api_key=abc123&page=2", "?api_key=…&page=2"},
		{"DB_PASSWORD: s3cret", "DB_PASSWORD: …"},
		{"DBPassword: s3cret", "DBPassword: …"},
		{`{"password":"unclosed`, `{"password":"…`},
		{"got eyJhbGciOiJI.eyJzdWIiOiJz.c2lnbmF0dXJl back", "got … back"},
		{"key ghp_" + strings.Repeat("a1", 18) + " used", "key … used"},
		{"paid with 4242 4242 4242 4242", "paid with …"},
		{"-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----\nok", "…\nok"},
		{"\x1b[31mpass\x1b[0mword=hunter2\u202e", "password=…"},
		{"\x1b]0;new title\x07hello\r\x00", "hello"},
		{"docker run --env ANY=value --rm", "docker run --env ANY=<redacted> --rm"},
	} {
		want := strings.ReplaceAll(tc.want, "…", hidden)
		got := maskText(tc.text)
		if got != want {
			t.Errorf("maskText(%q) = %q, want %q", tc.text, got, want)
		}
		if next := maskText(got); next != got {
			t.Errorf("second pass changed %q to %q", got, next)
		}
	}
}

func TestMaskTextPreservesOrdinaryLines(t *testing.T) {
	for _, s := range []string{
		"POST /checkout 201 163ms user=1054",
		"input_tokens=512 output_tokens=90 token_count=2 token_type=api",
		"command: not found", "[83] STATEMENT: SELECT 1", `{"msg":"command: not found","header_count":2}`,
		"password: null", "token expired", "basic authentication failed",
		"pass: 12, fail: 3", "GET https://shop.test:8443/p?mail=a@b.example",
		"at 1767177750000 took 16 ms", "order 4242424242424241 shipped",
		"see http://localhost:3000/@vite/client", "SELECT amount_cents FROM prices WHERE sku = $1",
	} {
		if got := maskText(s); got != s {
			t.Errorf("maskText(%q) = %q", s, got)
		}
	}
}

func BenchmarkMaskLogText(b *testing.B) {
	for name, s := range map[string]string{
		"typical":     "2026-12-31 17:37:34 [INFO] GET /orders 200 in 34ms",
		"json":        `{"time":"2026-12-31 17:37:34","level":"info","msg":"GET /orders 200 in 34ms","status":200}`,
		"identifiers": strings.Repeat("a.password_", maxLogChars/11),
		"base64":      strings.Repeat("eyJhbGciOiJIUzI1NiIs+/Zk", maxLogChars/24),
		"schemes":     strings.Repeat("a://b:", maxLogChars/6),
		"quotes":      strings.Repeat(`password=\"`, maxLogChars/11),
	} {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(s)))
			for b.Loop() {
				maskText(s)
			}
		})
	}
}
