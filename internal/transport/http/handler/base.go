package handler

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-api/service"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

func routerIDFromCtx(c *app.RequestContext) string {
	if name := string(c.Param("router_id")); name != "" {
		return name
	}
	if h := string(c.GetHeader("X-Ikuai-Router")); h != "" {
		return strings.TrimSpace(h)
	}
	return ""
}

func isDryRun(c *app.RequestContext) bool {
	q := strings.ToLower(strings.TrimSpace(string(c.Query("dry_run"))))
	if q == "1" || q == "true" || q == "yes" {
		return true
	}
	h := strings.ToLower(strings.TrimSpace(string(c.GetHeader("X-Ikuai-Dry-Run"))))
	return h == "1" || h == "true"
}

func managerFor(c *app.RequestContext) *ikuai.Manager {
	name := routerIDFromCtx(c)
	if name == "" {
		if m := ikuai.Get(); m != nil {
			return m
		}
		resp.InternalError(c, "ikuai client not initialized")
		return nil
	}
	m, err := ikuai.EnsureRouterByName(name)
	if err != nil {
		resp.NotFound(c, err.Error())
		return nil
	}
	return m
}

func ikuaiAPI(c *app.RequestContext) *service.APIClient {
	m := managerFor(c)
	if m == nil {
		return nil
	}
	api := m.API()
	if api == nil {
		resp.InternalError(c, "direct ikuai client not connected; use gateway endpoint for agent routers")
		return nil
	}
	return api
}

// rawCall executes a v4 request through Manager.RawCall, transparently handling
// both Direct routers and cross-network ikuai-agent routers.
func rawCall(ctx context.Context, c *app.RequestContext, method, path string, params map[string]string, body any) {
	m := managerFor(c)
	if m == nil {
		return
	}
	dry := isDryRun(c)
	raw, err := m.RawCall(ctx, method, path, params, body, dry)
	if err != nil {
		handleRawError(c, err)
		return
	}
	writeRawJSON(c, raw)
}

func handleRawError(c *app.RequestContext, err error) {
	if err == nil {
		return
	}
	// Preserve ikuai-api APIError status & code when present.
	type statusCoder interface {
		HTTPStatus() int
	}
	type apiErrLike interface {
		Error() string
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "3007") || strings.Contains(msg, "1008") || strings.Contains(msg, "unauthorized"):
		resp.Unauthorized(c, msg)
	case strings.Contains(msg, "10014") || strings.Contains(msg, "permission") || strings.Contains(msg, "denied"):
		resp.ErrorWithMessage(c, 1003, msg)
	case strings.Contains(msg, "3001") || strings.Contains(msg, "bad request") || strings.Contains(msg, "400"):
		resp.BadRequest(c, msg)
	case strings.Contains(msg, "not connected") || strings.Contains(msg, "offline") || strings.Contains(msg, "circuit"):
		resp.ErrorWithMessage(c, 1007, msg)
	default:
		resp.InternalError(c, msg)
	}
}

func writeRawJSON(c *app.RequestContext, raw json.RawMessage) {
	if len(raw) == 0 {
		resp.Success(c, map[string]any{})
		return
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		resp.Success(c, string(raw))
		return
	}
	resp.Success(c, decoded)
}

func queryParamsMap(c *app.RequestContext) map[string]string {
	out := map[string]string{}
	c.QueryArgs().VisitAll(func(k, v []byte) {
		key := string(k)
		if key == "dry_run" || key == "router_id" {
			return
		}
		out[key] = string(v)
	})
	if len(out) == 0 {
		return nil
	}
	return out
}
