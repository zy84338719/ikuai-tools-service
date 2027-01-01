package middleware

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
)

func TestRouterIDOf(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		// router_id sits as the 4th segment under /api/v1/ikuai/<id>/...
		{"/api/v1/ikuai/office/system/status", "office"},
		{"/api/v1/ikuai/home/firewall/acl", "home"},
		// resource groups are NOT treated as router ids.
		{"/api/v1/ikuai/system/status", ""},
		{"/api/v1/ikuai/firewall/acl", ""},
		{"/api/v1/ikuai/vpn/pptp", ""},
		{"/api/v1/ikuai/network/wan", ""},
		// non-ikuai paths.
		{"/api/v1/routers", ""},
		{"/api/v1/routers/office", ""},
		{"/health", ""},
	}
	for _, tt := range tests {
		if got := routerIDOf(tt.path); got != tt.want {
			t.Errorf("routerIDOf(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestIsPublic(t *testing.T) {
	for _, p := range []string{"/", "/health", "/live", "/ready", "/ping", "/version", "/ui", "/metrics", "/api/v1/auth/login"} {
		if !isPublic(p) {
			t.Errorf("isPublic(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"/api/v1/ikuai/office/system/status", "/api/v1/routers", "/api/v1/ikuai/office/firewall/acl"} {
		if isPublic(p) {
			t.Errorf("isPublic(%q) = true, want false", p)
		}
	}
}

func TestAuthDynamicKey(t *testing.T) {
	key := "old-key"
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	h.Use(Auth(func() string { return key }))
	h.GET("/api/v1/protected", func(_ context.Context, c *app.RequestContext) {
		c.String(200, "ok")
	})

	w := ut.PerformRequest(h.Engine, "GET", "/api/v1/protected", nil,
		ut.Header{Key: "X-API-Key", Value: "old-key"})
	if w.Code != 200 {
		t.Fatalf("old key rejected: %d", w.Code)
	}

	// Rotate the key at runtime (config hot-reload path): the middleware must
	// pick up the new value without reconstruction.
	key = "new-key"
	w = ut.PerformRequest(h.Engine, "GET", "/api/v1/protected", nil,
		ut.Header{Key: "X-API-Key", Value: "old-key"})
	if w.Code != 401 {
		t.Fatalf("stale key accepted after rotation: %d", w.Code)
	}
	w = ut.PerformRequest(h.Engine, "GET", "/api/v1/protected", nil,
		ut.Header{Key: "X-API-Key", Value: "new-key"})
	if w.Code != 200 {
		t.Fatalf("rotated key rejected: %d", w.Code)
	}

	// Empty key disables auth entirely.
	key = ""
	w = ut.PerformRequest(h.Engine, "GET", "/api/v1/protected", nil)
	if w.Code != 200 {
		t.Fatalf("empty key should disable auth, got %d", w.Code)
	}
}
