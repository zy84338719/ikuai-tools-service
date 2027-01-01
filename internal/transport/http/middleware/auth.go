package middleware

import (
	"context"
	"crypto/subtle"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

const CtxKeyActor = "actor"

var publicPrefixes = []string{
	"/health", "/live", "/ready", "/ping", "/version",
	"/ui", "/metrics", "/assets", "/favicon.ico",
	"/api/v1/auth/login", "/api/v1/auth/status",
}

func isPublic(path string) bool {
	if path == "/" {
		return true
	}
	// Only /api/* paths require authentication; static SPA shell routes load publicly
	// and handle login gate on the client / API 401.
	if !strings.HasPrefix(path, "/api/") {
		return true
	}
	for _, p := range publicPrefixes {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func extractAPIKey(c *app.RequestContext) string {
	if v := string(c.GetHeader("X-API-Key")); v != "" {
		return strings.TrimSpace(v)
	}
	auth := string(c.GetHeader("Authorization"))
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	if cookie := string(c.Cookie("ikuai_token")); cookie != "" {
		return strings.TrimSpace(cookie)
	}
	if q := string(c.Query("token")); q != "" {
		return strings.TrimSpace(q)
	}
	return ""
}

// Auth enforces API key authentication on /api/* requests. keyFn is evaluated
// per request so key rotation through config hot-reload takes effect without a
// restart; an empty returned key disables authentication.
func Auth(keyFn func() string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		apiKey := keyFn()
		enabled := apiKey != ""
		if !enabled || isPublic(string(c.URI().Path())) {
			if !enabled {
				c.Set(CtxKeyActor, "anonymous")
			}
			c.Next(ctx)
			return
		}
		provided := extractAPIKey(c)
		if provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(apiKey)) != 1 {
			resp.Unauthorized(c, "missing or invalid API key")
			c.Abort()
			return
		}
		c.Set(CtxKeyActor, "admin")
		c.Next(ctx)
	}
}
