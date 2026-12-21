package middleware

import "testing"

func TestEnrichMCPAuditPathRedactsArguments(t *testing.T) {
	raw := []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"block_client","arguments":{"mac":"aa:bb:cc:dd:ee:ff","reason":"sensitive note"}}}`)
	got := enrichMCPAuditPath("/api/v1/mcp", raw)
	want := "/api/v1/mcp?method=tools%2Fcall&tool=block_client"
	if got != want {
		t.Fatalf("enrichMCPAuditPath() = %q, want %q", got, want)
	}
	if got == "" || stringContainsAny(got, "aa:bb:cc:dd:ee:ff", "sensitive") {
		t.Fatalf("enrichMCPAuditPath leaked arguments: %q", got)
	}
}

func stringContainsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
	}
	return false
}
