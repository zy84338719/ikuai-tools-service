package handler

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── IP / IPv6 Group (Direct + Agent unified via rawCall) ──────────────────────

func ListIPGroup(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/ip-objects", queryParamsMap(c), nil)
}

func ListIPv6Group(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/ip6-objects", queryParamsMap(c), nil)
}

func AddIPGroup(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if name, _ := req["group_name"].(string); name == "" {
		resp.BadRequest(c, "group_name is required")
		return
	}
	rawCall(ctx, c, "POST", "/ip-objects", nil, req)
}

func EditIPGroup(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/ip-objects", nil, req)
}

func DeleteIPGroup(ctx context.Context, c *app.RequestContext) {
	id := firstIDFromParam(string(c.Param("ids")))
	if id == "" {
		resp.BadRequest(c, "invalid ids")
		return
	}
	rawCall(ctx, c, "DELETE", "/ip-objects/"+id, nil, nil)
}

// ── Five-Tuple Stream Rules → /routing/five-tuple-rules ───────────────────────

func ListStreamIPPort(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/routing/five-tuple-rules", queryParamsMap(c), nil)
}

func AddStreamIPPort(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if req["enabled"] == nil {
		req["enabled"] = "yes"
	}
	rawCall(ctx, c, "POST", "/routing/five-tuple-rules", nil, req)
}

func EditStreamIPPort(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/routing/five-tuple-rules", nil, req)
}

func DeleteStreamIPPort(ctx context.Context, c *app.RequestContext) {
	id := firstIDFromParam(string(c.Param("ids")))
	if id == "" {
		resp.BadRequest(c, "invalid ids")
		return
	}
	rawCall(ctx, c, "DELETE", "/routing/five-tuple-rules/"+id, nil, nil)
}

// ── Conn Limit → /security/peerconn/rules ─────────────────────────────────────

func ListConnLimit(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/security/peerconn/rules", queryParamsMap(c), nil)
}

func AddConnLimit(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/security/peerconn/rules", nil, req)
}

func EditConnLimit(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/security/peerconn/rules", nil, req)
}

func DeleteConnLimit(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/security/peerconn/rules/"+id, nil, nil)
}

func firstIDFromParam(raw string) string {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) == 0 {
		return ""
	}
	return strings.TrimSpace(parts[0])
}
