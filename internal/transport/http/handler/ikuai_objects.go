package handler

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── All 7 Object Groups (IP / IPv6 / MAC / Domain / Port / Protocol / Time) + Reverse Reference Lookup ──
// Routed through rawCall so both Direct and cross-network Agent routers work seamlessly.

func ListIP6Objects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/objects/ip6-objects", queryParamsMap(c), nil)
}
func AddIP6Objects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/objects/ip6-objects", nil, req)
}
func EditIP6Objects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/objects/ip6-objects", nil, req)
}
func DeleteIP6Objects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/objects/ip6-objects/"+id, nil, nil)
}

func ListMacObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/objects/mac-objects", queryParamsMap(c), nil)
}
func AddMacObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/objects/mac-objects", nil, req)
}
func EditMacObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/objects/mac-objects", nil, req)
}
func DeleteMacObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/objects/mac-objects/"+id, nil, nil)
}

func ListDomainObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/objects/domain-objects", queryParamsMap(c), nil)
}
func AddDomainObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/objects/domain-objects", nil, req)
}
func EditDomainObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/objects/domain-objects", nil, req)
}
func DeleteDomainObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/objects/domain-objects/"+id, nil, nil)
}

func ListPortObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/objects/port-objects", queryParamsMap(c), nil)
}
func AddPortObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/objects/port-objects", nil, req)
}
func EditPortObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/objects/port-objects", nil, req)
}
func DeletePortObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/objects/port-objects/"+id, nil, nil)
}

func ListProtocolObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/objects/proto-objects", queryParamsMap(c), nil)
}
func AddProtocolObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/objects/proto-objects", nil, req)
}
func EditProtocolObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/objects/proto-objects", nil, req)
}
func DeleteProtocolObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/objects/proto-objects/"+id, nil, nil)
}

func ListTimeObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/objects/time-objects", queryParamsMap(c), nil)
}
func AddTimeObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/objects/time-objects", nil, req)
}
func EditTimeObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/objects/time-objects", nil, req)
}
func DeleteTimeObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/objects/time-objects/"+id, nil, nil)
}

func objectRefsV4Path(objType string) string {
	switch strings.ToLower(strings.TrimSpace(objType)) {
	case "ip", "ip-objects":
		return "/objects/ip-objects/refs"
	case "mac", "mac-objects":
		return "/objects/mac-objects/refs"
	case "port", "port-objects":
		return "/objects/port-objects/refs"
	case "domain", "domain-objects":
		return "/objects/domain-objects/refs"
	case "ip6", "ipv6", "ip6-objects":
		return "/objects/ip6-objects/refs"
	case "proto", "protocol", "proto-objects":
		return "/objects/proto-objects/refs"
	case "time", "time-objects":
		return "/objects/time-objects/refs"
	default:
		return ""
	}
}

// GetObjectRefs queries iKuai v4 reverse reference graph for an object group type.
func GetObjectRefs(ctx context.Context, c *app.RequestContext) {
	target := objectRefsV4Path(string(c.Param("type")))
	if target == "" {
		resp.BadRequest(c, "unsupported object type")
		return
	}
	rawCall(ctx, c, "GET", target, queryParamsMap(c), nil)
}
