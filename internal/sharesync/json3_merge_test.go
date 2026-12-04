package sharesync

import "testing"

func TestMergeJSON3(t *testing.T) {
	base := `{"permissions":{"allow":["Bash(ls)"]}}`
	for _, tc := range []struct{ name, base, cur, inc, want string }{
		{"both add to a list", base, `{"permissions":{"allow":["Bash(ls)","Bash(make)"]}}`, `{"permissions":{"allow":["Bash(ls)","Bash(go test)"]}}`, `{"permissions":{"allow":["Bash(ls)","Bash(make)","Bash(go test)"]}}`},
		{"one removes, one adds", base, `{"permissions":{"allow":[]}}`, `{"permissions":{"allow":["Bash(ls)","Bash(go test)"]}}`, `{"permissions":{"allow":["Bash(go test)"]}}`},
		{"no base keeps both", "", `{"a":1}`, `{"b":2}`, `{"a":1,"b":2}`},
		{"both change a value: incoming", `{"a":1}`, `{"a":2}`, `{"a":3}`, `{"a":3}`},
		{"empty incoming never replaces", base, `{"a":1}`, `{}`, `{"a":1}`},
		{"empty current takes incoming", base, `{}`, `{"a":1}`, `{"a":1}`},
		{"keeps current's layout", "", "{\n  \"a\": 1\n}\n", `{"b":2}`, "{\n  \"a\": 1,\n  \"b\": 2\n}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b []byte
			if tc.base != "" {
				b = []byte(tc.base)
			}
			got, err := MergeJSON3(b, []byte(tc.cur), []byte(tc.inc))
			if err != nil || string(got) != tc.want {
				t.Fatalf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
	if _, err := MergeJSON3(nil, []byte(`{"a":`), []byte(`{}`)); err == nil {
		t.Fatal("merged a document that does not parse")
	}
}
