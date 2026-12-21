package ikuai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	ikuaiapi "github.com/zy84338719/ikuai-api"
)

// newRegistry builds an empty Registry for testing (the package-global one is
// shared, so tests use a fresh local instance).
func newRegistry() *Registry {
	return &Registry{managers: map[string]*Manager{}}
}

// stubManager builds a Manager with nil client/api — enough to exercise the
// registry's map bookkeeping without spinning up real SDK clients.
func stubManager(name string) *Manager {
	return &Manager{name: name}
}

func TestRegistryAddGetDefault(t *testing.T) {
	r := newRegistry()
	if r.Default() != nil {
		t.Fatal("empty registry default should be nil")
	}
	if got := r.Get("nope"); got != nil {
		t.Errorf("Get on missing key = %v, want nil", got)
	}

	m1 := stubManager("office")
	r.Add("office", m1)
	if r.Default() == nil || r.Default().name != "office" {
		t.Errorf("first Add should become default, got %v", r.Default())
	}
	if got := r.Get("office"); got != m1 {
		t.Error("Get should return the added manager")
	}

	m2 := stubManager("home")
	r.Add("home", m2)
	// default stays the first one.
	if r.Default().name != "office" {
		t.Errorf("default changed after second Add: %v", r.Default())
	}
	if names := r.Names(); len(names) != 2 {
		t.Errorf("Names() = %v, want 2 entries", names)
	}
}

func TestRegistryRemoveReelectsDefault(t *testing.T) {
	r := newRegistry()
	r.Add("office", stubManager("office"))
	r.Add("home", stubManager("home"))
	if r.Default().name != "office" {
		t.Fatalf("default = %v, want office", r.Default())
	}

	r.Remove("office")
	if r.Default() == nil {
		t.Fatal("default nil after removing current default; should re-elect")
	}
	if r.Default().name != "home" {
		t.Errorf("re-elected default = %v, want home", r.Default())
	}
	if r.Get("office") != nil {
		t.Error("removed manager should be gone")
	}

	// Remove the last one.
	r.Remove("home")
	if r.Default() != nil {
		t.Errorf("default = %v after removing all, want nil", r.Default())
	}
}

func TestRegistryRemoveMissingIsNoop(t *testing.T) {
	r := newRegistry()
	r.Add("office", stubManager("office"))
	r.Remove("nonexistent") // must not panic / change state
	if r.Get("office") == nil {
		t.Error("removing a missing key should not affect existing entries")
	}
}

func TestRawCallClientErrorsDoNotTripBreaker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4.0/bad-param":
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 3001, "message": "parameter error"})
		case "/Action/call":
			var body struct {
				FuncName string `json:"func_name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.FuncName == "bad_action" {
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 3001, "message": "invalid params"})
				return
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "Success", "results": map[string]any{"ok": true}})
		default:
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "Success", "data": map[string]any{"ok": true}})
		}
	}))
	defer srv.Close()

	m, err := buildDirectManager("test-brk", srv.URL, "tok", "", "", true, 5)
	if err != nil {
		t.Fatalf("buildDirectManager: %v", err)
	}

	// Trigger >5 consecutive 400 / business 3001 errors on both RawCall and SessionActionCall.
	for i := 0; i < 6; i++ {
		if _, err := m.RawCall(context.Background(), "GET", "/bad-param", nil, nil, false); err == nil || strings.Contains(err.Error(), "circuit") {
			t.Fatalf("RawCall iter %d: expected non-circuit 400 error, got %v", i, err)
		}
		if _, err := m.SessionActionCall(context.Background(), "bad_action", "start", nil, false); err == nil || strings.Contains(err.Error(), "circuit") {
			t.Fatalf("SessionActionCall iter %d: expected non-circuit 3001 error, got %v", i, err)
		}
	}

	// Subsequent healthy calls must still pass immediately.
	if _, err := m.RawCall(context.Background(), "GET", "/ok", nil, nil, false); err != nil {
		t.Fatalf("healthy RawCall failed after client errors: %v", err)
	}
	if _, err := m.SessionActionCall(context.Background(), "iperf", "show", nil, false); err != nil {
		t.Fatalf("healthy SessionActionCall failed after client errors: %v", err)
	}

	// Ensure helper itself behaves as expected on nil and NetworkError.
	if !isBreakerAcceptableErr(nil) || isBreakerAcceptableErr(&ikuaiapi.NetworkError{Message: "dial tcp: refused"}) {
		t.Fatal("unexpected isBreakerAcceptableErr result")
	}
}
