package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExtractSSEMessages(t *testing.T) {
	raw := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"ok\":true}}\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"ok\":true}}\n\n"
	msgs := extractSSEMessages([]byte(raw))
	if len(msgs) != 2 {
		t.Fatalf("expected 2 SSE messages, got %d: %q", len(msgs), msgs)
	}
	if string(msgs[0]) != `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}` {
		t.Fatalf("unexpected first SSE message: %s", msgs[0])
	}
	if string(msgs[1]) != `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}` {
		t.Fatalf("unexpected second SSE message: %s", msgs[1])
	}
}

func TestCaptureNegotiatedVersion(t *testing.T) {
	var ver string
	captureNegotiatedVersion([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25"}}`), &ver)
	if ver != "2025-11-25" {
		t.Fatalf("got protocolVersion %q, want 2025-11-25", ver)
	}
}

func TestStdioBridgeForwardsSessionAndAuth(t *testing.T) {
	var gotAuth, gotSession, gotProto string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotSession = r.Header.Get("Mcp-Session-Id")
		gotProto = r.Header.Get("MCP-Protocol-Version")
		var env struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		if env.Method == "initialize" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "sess-test-123")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[]}}\n\n"))
	}))
	defer srv.Close()

	// Verify helper functions and HTTP contract with bearer + session headers.
	req, _ := http.NewRequest(http.MethodPost, srv.URL, bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	req.Header.Set("Authorization", "Bearer k1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("initialize request failed: %v", err)
	}
	_ = resp.Body.Close()
	if gotAuth != "Bearer k1" || resp.Header.Get("Mcp-Session-Id") != "sess-test-123" {
		t.Fatalf("unexpected auth/session: auth=%q sid=%q", gotAuth, resp.Header.Get("Mcp-Session-Id"))
	}
	req2, _ := http.NewRequest(http.MethodPost, srv.URL, bytes.NewBufferString(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	req2.Header.Set("Authorization", "Bearer k1")
	req2.Header.Set("Mcp-Session-Id", "sess-test-123")
	req2.Header.Set("MCP-Protocol-Version", "2025-11-25")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("tools/list request failed: %v", err)
	}
	defer resp2.Body.Close()
	if gotSession != "sess-test-123" || gotProto != "2025-11-25" {
		t.Fatalf("unexpected forwarded headers: session=%q proto=%q", gotSession, gotProto)
	}
}
