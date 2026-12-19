package handler

import (
	"context"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	routerapp "github.com/zy84338719/ikuai-tools-service/internal/app/router"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

func routerSvc() *routerapp.Service { return routerapp.NewService() }

// ListRouters lists all configured routers (tokens redacted).
func ListRouters(ctx context.Context, c *app.RequestContext) {
	rs, err := routerSvc().List(ctx)
	if err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, rs)
}

// RouterHealthBatch returns live reachability + latency for every registered router.
func RouterHealthBatch(ctx context.Context, c *app.RequestContext) {
	rs, err := routerSvc().List(ctx)
	if err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	type healthItem struct {
		RouterID string `json:"router_id"`
		Mode     string `json:"mode"`
		Status   string `json:"status"`
		Latency  int64  `json:"latency"`
		Online   bool   `json:"online"`
	}
	items := make([]healthItem, 0, len(rs))
	for _, r := range rs {
		st := "offline"
		if m := ikuai.GetRegistry().Get(r.Name); m != nil && m.IsConnected() {
			st = "online"
		} else if r.LastStatus != "" {
			st = r.LastStatus
		}
		items = append(items, healthItem{
			RouterID: r.Name,
			Mode:     r.Mode,
			Status:   st,
			Latency:  r.LastLatency,
			Online:   st == "online",
		})
	}
	resp.Success(c, map[string]any{"health": items})
}

// TestRouter checks connectivity to a single configured router.
func TestRouter(ctx context.Context, c *app.RequestContext) {
	name := string(c.Param("name"))
	m, err := ikuai.EnsureRouterByName(name)
	if err != nil {
		resp.NotFound(c, err.Error())
		return
	}
	if m.IsAgent() {
		resp.Success(c, map[string]any{
			"router_id": name,
			"mode":      "agent",
			"online":    m.IsConnected(),
		})
		return
	}
	start := time.Now()
	pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, err = m.RawCall(pctx, "GET", "/monitoring/system", nil, nil, false)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		resp.Success(c, map[string]any{
			"router_id": name,
			"mode":      "direct",
			"online":    false,
			"latency":   latency,
			"error":     err.Error(),
		})
		return
	}
	resp.Success(c, map[string]any{
		"router_id": name,
		"mode":      "direct",
		"online":    true,
		"latency":   latency,
	})
}

// GetRouter returns one router by name.
func GetRouter(ctx context.Context, c *app.RequestContext) {
	name := string(c.Param("name"))
	r, err := routerSvc().GetByName(ctx, name)
	if err != nil {
		resp.NotFound(c, err.Error())
		return
	}
	resp.Success(c, r)
}

// CreateRouter adds a new router (direct or agent) and registers it live.
func CreateRouter(ctx context.Context, c *app.RequestContext) {
	var req routerapp.CreateRouterReq
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	r, err := routerSvc().Create(ctx, &req)
	if err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	registerRouter(ctx, r.Name)
	resp.Success(c, r)
}

// UpdateRouter edits a router and reconnects it live.
func UpdateRouter(ctx context.Context, c *app.RequestContext) {
	name := string(c.Param("name"))
	var req routerapp.UpdateRouterReq
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	r, err := routerSvc().Update(ctx, name, &req)
	if err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	ikuai.GetRegistry().Remove(name)
	registerRouter(ctx, name)
	resp.Success(c, r)
}

// DeleteRouter removes a router and closes its connection.
func DeleteRouter(ctx context.Context, c *app.RequestContext) {
	name := string(c.Param("name"))
	if err := routerSvc().Delete(ctx, name); err != nil {
		resp.NotFound(c, err.Error())
		return
	}
	ikuai.GetRegistry().Remove(name)
	resp.Success(c, nil)
}

func registerRouter(ctx context.Context, name string) {
	rs, err := routerSvc().AllForManager(ctx)
	if err != nil {
		return
	}
	for i := range rs {
		if rs[i].Name != name {
			continue
		}
		m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
			Name:     rs[i].Name,
			Mode:     rs[i].Mode,
			AgentID:  rs[i].AgentID,
			BaseURL:  rs[i].BaseURL,
			Token:    rs[i].Token,
			Insecure: rs[i].Insecure,
			Timeout:  rs[i].Timeout,
		})
		if err != nil {
			return
		}
		ikuai.GetRegistry().Add(name, m)
		return
	}
}
