package middleware

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/concurrency/gopool"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/logger"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/gorm"
)

// writeMethods are the HTTP verbs that mutate state and therefore get audited.
var writeMethods = map[string]bool{
	"POST": true, "PUT": true, "PATCH": true, "DELETE": true,
}

// Audit records every mutating request to the audit_logs table. It runs after
// the handler completes so it can capture the response status. Failures to
// write an audit record are logged but never break the request.
func Audit() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		method := string(c.Method())
		if !writeMethods[method] {
			c.Next(ctx)
			return
		}

		path := string(c.URI().Path())
		if path == "/api/v1/mcp" {
			path = enrichMCPAuditPath(path, c.Request.Body())
		}
		reqID := string(c.GetHeader(headerRequestID))
		actor := actorOf(c)
		routerID := routerIDOf(path)

		c.Next(ctx)

		// Record asynchronously (gopool: bounded, panic-safe) so it never
		// blocks the response. Values are captured before c.Next returns —
		// the RequestContext is not safe to touch from another goroutine.
		ip := c.ClientIP()
		status := c.Response.StatusCode()
		gopool.Go(func() {
			recordAudit(actor, method, path, routerID, status, reqID, ip)
		})
	}
}

// actorOf reads the actor set by the Auth middleware, defaulting to anonymous.
func actorOf(c *app.RequestContext) string {
	if v, exists := c.Get(CtxKeyActor); exists {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return "anonymous"
}

// routerIDOf extracts a :router_id path segment if present (used once the
// multi-router routing lands). Returns "" otherwise.
func routerIDOf(path string) string {
	// Path shapes like /api/v1/ikuai/<router_id>/... — best-effort extraction.
	parts := strings.Split(strings.Trim(path, "/"), "/")
	// /api/v1/ikuai/<router_id>/system/...
	if len(parts) >= 4 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "ikuai" {
		seg := parts[3]
		// Only treat as router id if it's not a known top-level resource group.
		if !isResourceGroup(seg) {
			return seg
		}
	}
	return ""
}

// isResourceGroup lists the resource groups that sit directly under
// /api/v1/ikuai/ (so routerIDOf does not mistake them for a router id).
var resourceGroups = map[string]bool{
	"system": true, "firewall": true, "network": true,
	"vpn": true, "sync": true,
}

func isResourceGroup(seg string) bool {
	return resourceGroups[seg]
}

// enrichMCPAuditPath appends JSON-RPC method and tool name (never arguments) so
// MCP invocations appear meaningfully in audit logs without leaking sensitive data.
func enrichMCPAuditPath(path string, body []byte) string {
	if len(body) == 0 || len(body) > 64*1024 {
		return path
	}
	var env struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Method == "" {
		return path
	}
	q := url.Values{}
	q.Set("method", env.Method)
	if env.Method == "tools/call" && env.Params.Name != "" {
		q.Set("tool", env.Params.Name)
	}
	return path + "?" + q.Encode()
}

func recordAudit(actor, method, path, routerID string, status int, reqID, ip string) {
	if db.DB == nil {
		return
	}
	entry := &model.AuditLog{
		Actor:    actor,
		Method:   method,
		Path:     path,
		RouterID: routerID,
		Status:   status,
		ReqID:    reqID,
		IP:       ip,
	}
	// Use a fresh short-timeout context for the background write.
	gctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.DB.WithContext(gctx).Create(entry).Error; err != nil {
		// Never fail the request over an audit write; just log.
		if err != gorm.ErrRecordNotFound {
			logger.Error("audit log write failed", "err", err, "path", path)
		}
	}
}
