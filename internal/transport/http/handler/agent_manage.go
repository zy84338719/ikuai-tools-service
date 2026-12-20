package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/agenthub"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

var globalAgentHub *agenthub.Hub

// SetAgentHub wires the Kitex AgentHub into the HTTP handlers.
func SetAgentHub(h *agenthub.Hub) {
	globalAgentHub = h
}

// ListAgents returns all paired cross-network agents annotated with online state.
func ListAgents(ctx context.Context, c *app.RequestContext) {
	if globalAgentHub == nil {
		resp.InternalError(c, "agent hub disabled")
		return
	}
	list, err := globalAgentHub.ListAgents(ctx)
	if err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, list)
}

// CreateEnrollmentToken generates a one-time pairing token for a new ikuai-agent.
func CreateEnrollmentToken(ctx context.Context, c *app.RequestContext) {
	if globalAgentHub == nil {
		resp.InternalError(c, "agent hub disabled")
		return
	}
	var req struct {
		Name           string `json:"name"`
		RouterComment  string `json:"router_comment"`
		PermissionMode string `json:"permission_mode"`
		TTLHours       int    `json:"ttl_hours"`
	}
	_ = c.BindAndValidate(&req)
	if req.TTLHours <= 0 {
		req.TTLHours = 24
	}
	if req.PermissionMode == "" {
		req.PermissionMode = "read_proxy"
	}
	plain, rec, err := globalAgentHub.CreateEnrollmentToken(ctx, req.Name, req.RouterComment, req.PermissionMode, time.Duration(req.TTLHours)*time.Hour)
	if err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, map[string]any{
		"token":           plain,
		"token_prefix":    rec.TokenPrefix,
		"name":            rec.Name,
		"router_comment":  rec.RouterComment,
		"permission_mode": rec.PermissionMode,
		"expires_at":      rec.ExpiresAt,
	})
}

// ListEnrollmentTokens lists recently issued pairing tokens (hashes never exposed).
func ListEnrollmentTokens(ctx context.Context, c *app.RequestContext) {
	if globalAgentHub == nil {
		resp.InternalError(c, "agent hub disabled")
		return
	}
	list, err := globalAgentHub.ListEnrollmentTokens(ctx)
	if err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, list)
}

// UpdateAgent updates permission_mode, report_interval_sec, or paused state.
func UpdateAgent(ctx context.Context, c *app.RequestContext) {
	if globalAgentHub == nil {
		resp.InternalError(c, "agent hub disabled")
		return
	}
	id := string(c.Param("id"))
	var req struct {
		PermissionMode    *string `json:"permission_mode"`
		ReportIntervalSec *int    `json:"report_interval_sec"`
		Paused            *bool   `json:"paused"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	ag, err := globalAgentHub.UpdateAgent(ctx, id, req.PermissionMode, req.ReportIntervalSec, req.Paused)
	if err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	resp.Success(c, ag)
}

// DeleteAgent unpairs an agent and removes its linked router.
func DeleteAgent(ctx context.Context, c *app.RequestContext) {
	if globalAgentHub == nil {
		resp.InternalError(c, "agent hub disabled")
		return
	}
	id := string(c.Param("id"))
	if err := globalAgentHub.DeleteAgent(ctx, id); err != nil {
		resp.NotFound(c, err.Error())
		return
	}
	resp.Success(c, nil)
}

// ListAgentTelemetry returns recent historical telemetry snapshots for a router.
func ListAgentTelemetry(ctx context.Context, c *app.RequestContext) {
	routerName := routerIDFromCtx(c)
	limit := 60
	if raw := string(c.Query("limit")); raw != "" {
		_, _ = fmt.Sscanf(raw, "%d", &limit)
	}
	if limit <= 0 || limit > 500 {
		limit = 60
	}
	gdb := db.GetDB()
	if gdb == nil {
		resp.InternalError(c, "database not initialized")
		return
	}
	var rows []model.TelemetrySample
	if err := gdb.WithContext(ctx).
		Where("router_name = ?", routerName).
		Order("collected_at DESC").
		Limit(limit).
		Find(&rows).Error; err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	// Reverse to chronological order.
	for i, j := 0, len(rows)-1; i < j; i, j = i + 1, j - 1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	resp.Success(c, rows)
}

// StreamRouterTelemetry serves an SSE channel of real-time telemetry updates for
// a router (primarily used for Agent-backed routers; also emits keepalive pings
// for Direct routers so UI polling stays synchronized).
func StreamRouterTelemetry(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	routerName := m.Name()

	c.SetContentType("text/event-stream; charset=utf-8")
	c.Response.Header.Set("Cache-Control", "no-cache")
	c.Response.Header.Set("Connection", "keep-alive")

	var events chan agenthub.TelemetryEvent
	var unsub func()
	if globalAgentHub != nil {
		events, unsub = globalAgentHub.Subscribe(routerName)
		defer unsub()
	}

	// Emit initial snapshot immediately so browser renders instantly.
	if payload, err := buildOverviewPayload(ctx, m); err == nil {
		_, _ = fmt.Fprintf(c, "event: overview\ndata: %s\n\n", payload)
		c.Flush()
	}

	pingTicker := time.NewTicker(15 * time.Second)
	defer pingTicker.Stop()

	doneCh := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(doneCh)
	}()

	for {
		select {
		case <-doneCh:
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			if ev.Sample != nil {
				if b, err := json.Marshal(ev.Sample); err == nil {
					_, _ = fmt.Fprintf(c, "event: telemetry\ndata: %s\n\n", b)
					c.Flush()
				}
			}
		case <-pingTicker.C:
			_, _ = fmt.Fprintf(c, ": ping %d\n\n", time.Now().Unix())
			c.Flush()
		}
	}
}
