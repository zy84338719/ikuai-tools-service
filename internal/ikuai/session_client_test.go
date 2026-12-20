package ikuai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSessionActionCallAutoLoginAnd1008Retry(t *testing.T) {
	var loginCount int32
	var callCount int32
	var sessionExpiredOnce int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/Action/login":
			atomic.AddInt32(&loginCount, 1)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["username"] != "admin" || body["passwd"] == "" || body["pass"] == "" {
				_, _ = w.Write([]byte(`{"code":1002,"message":"invalid credentials"}`))
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "sess_key", Value: "sess_ok", Path: "/"})
			_, _ = w.Write([]byte(`{"code":0,"message":"成功","Result":10000}`))
		case "/Action/call":
			atomic.AddInt32(&callCount, 1)
			c, err := r.Cookie("sess_key")
			if err != nil || c.Value != "sess_ok" {
				_, _ = w.Write([]byte(`{"code":1008,"message":"会话已过期"}`))
				return
			}
			if atomic.LoadInt32(&sessionExpiredOnce) == 0 {
				// Simulate server-side session expiry on first call to verify auto re-login + retry.
				atomic.StoreInt32(&sessionExpiredOnce, 1)
				_, _ = w.Write([]byte(`{"code":1008,"message":"会话已过期"}`))
				return
			}
			var body struct {
				FuncName string         `json:"func_name"`
				Action   string         `json:"action"`
				Param    map[string]any `json:"param"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = body
			_, _ = w.Write([]byte(`{"code":0,"message":"Success","results":{"data":[{"id":1,"name":"jumpserver"}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	m, err := BuildFromRouter(RouterSpec{
		Name: "vm-test", Mode: "direct", BaseURL: srv.URL, Token: "tok", Username: "admin", Password: "secret", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("BuildFromRouter: %v", err)
	}

	raw, err := m.SessionActionCall(context.Background(), "qemu", "show", map[string]any{"TYPE": "total,data"}, false)
	if err != nil {
		t.Fatalf("SessionActionCall failed: %v", err)
	}
	if err := ParseActionEnvelope(raw); err != nil {
		t.Fatalf("ParseActionEnvelope failed: %v", err)
	}
	if !strings.Contains(string(raw), "jumpserver") {
		t.Fatalf("unexpected payload: %s", string(raw))
	}
	if got := atomic.LoadInt32(&loginCount); got != 2 {
		t.Fatalf("expected 2 logins (initial + 1008 refresh), got %d", got)
	}
}

func TestSessionActionCall404DoesNotTripBreaker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<html>404 Not Found</html>"))
	}))
	defer srv.Close()

	m, err := BuildFromRouter(RouterSpec{
		Name: "notfound-test", Mode: "direct", BaseURL: srv.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("BuildFromRouter: %v", err)
	}

	for i := 0; i < 8; i++ {
		_, err := m.SessionActionCall(context.Background(), "docker", "show", map[string]any{"TYPE": "docker_status"}, false)
		if err == nil || !strings.Contains(err.Error(), "404") {
			t.Fatalf("attempt %d: expected 404 error, got %v", i, err)
		}
		if strings.Contains(err.Error(), "circuit") {
			t.Fatalf("attempt %d: 404 must NOT open router circuit breaker, got %v", i, err)
		}
	}
}
