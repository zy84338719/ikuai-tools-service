package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

func TestSecurityHeadersMiddleware(t *testing.T) {
	ctx := context.Background()
	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/v1/routers")

	mw := SecurityHeaders()
	mw(ctx, c)

	if got := string(c.Response.Header.Peek("X-Content-Type-Options")); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := string(c.Response.Header.Peek("X-Frame-Options")); got != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options = %q, want SAMEORIGIN", got)
	}
	if got := string(c.Response.Header.Peek("Referrer-Policy")); got != "strict-origin-when-cross-origin" {
		t.Fatalf("Referrer-Policy = %q, want strict-origin-when-cross-origin", got)
	}
	_ = httptest.NewRecorder()
	_ = http.StatusOK
}
