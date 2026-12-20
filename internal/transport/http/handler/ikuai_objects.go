package handler

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── All 7 Object Groups (IP / IPv6 / MAC / Domain / Port / Protocol / Time) + Reverse Reference Lookup ──
// Routed through rawCall so both Direct and cross-network Agent routers work seamlessly.
// Paths match real iKuai v4.0.303 firmware (/ip-objects, /mac-objects, etc., and /<type>-objects/ref).

func ListIP6Objects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/ip6-objects", queryParamsMap(c), nil)
}
func AddIP6Objects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/ip6-objects", nil, req)
}
func EditIP6Objects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/ip6-objects", nil, req)
}
func DeleteIP6Objects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/ip6-objects/"+id, nil, nil)
}

func ListMacObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/mac-objects", queryParamsMap(c), nil)
}
func AddMacObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/mac-objects", nil, req)
}
func EditMacObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/mac-objects", nil, req)
}
func DeleteMacObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/mac-objects/"+id, nil, nil)
}

func ListDomainObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/domain-objects", queryParamsMap(c), nil)
}
func AddDomainObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/domain-objects", nil, req)
}
func EditDomainObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/domain-objects", nil, req)
}
func DeleteDomainObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/domain-objects/"+id, nil, nil)
}

func ListPortObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/port-objects", queryParamsMap(c), nil)
}
func AddPortObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/port-objects", nil, req)
}
func EditPortObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/port-objects", nil, req)
}
func DeletePortObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/port-objects/"+id, nil, nil)
}

func ListProtocolObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/proto-objects", queryParamsMap(c), nil)
}
func AddProtocolObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/proto-objects", nil, req)
}
func EditProtocolObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/proto-objects", nil, req)
}
func DeleteProtocolObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/proto-objects/"+id, nil, nil)
}

func ListTimeObjects(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/time-objects", queryParamsMap(c), nil)
}
func AddTimeObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/time-objects", nil, req)
}
func EditTimeObjects(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/time-objects", nil, req)
}
func DeleteTimeObjects(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/time-objects/"+id, nil, nil)
}

func objectRefsV4Path(objType string) string {
	switch strings.ToLower(strings.TrimSpace(objType)) {
	case "ip", "ip-objects":
		return "/ip-objects/ref"
	case "mac", "mac-objects":
		return "/mac-objects/ref"
	case "port", "port-objects":
		return "/port-objects/ref"
	case "domain", "domain-objects":
		return "/domain-objects/ref"
	case "ip6", "ipv6", "ip6-objects":
		return "/ip6-objects/ref"
	case "proto", "protocol", "proto-objects":
		return "/proto-objects/ref"
	case "time", "time-objects":
		return "/time-objects/ref"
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
