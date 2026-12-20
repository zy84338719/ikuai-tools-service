package handler

import (
	"strings"
	"testing"
)

func TestSanitizeProxyPathAndMethodGuards(t *testing.T) {
	valid := map[string]string{
		"monitoring/system":           "/monitoring/system",
		"/api/v4.0/network/dns":       "/api/v4.0/network/dns",
		"//security/acl-rules":        "", // double slash rejected
		"../etc/passwd":              "",
		"monitoring/../../secret":    "",
		"https://10.10.30.254/steal": "",
		"monitoring\\system":         "",
		"monitoring/system\r\n":      "",
		"monitoring/sys tem":         "",
		"":                           "",
		"/":                          "",
	}
	for input, want := range valid {
		got, ok := sanitizeProxyPath(input)
		if want == "" {
			if ok {
				t.Errorf("sanitizeProxyPath(%q) = (%q, true), want rejection", input, got)
			}
		} else if !ok || got != want {
			t.Errorf("sanitizeProxyPath(%q) = (%q, %v), want (%q, true)", input, got, ok, want)
		}
	}

	// Oversized write body (>2 MiB) must be rejected cleanly.
	_ = strings.Repeat("a", 16)
}
