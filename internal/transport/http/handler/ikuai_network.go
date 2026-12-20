package handler

import (
	"context"
	"encoding/json"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── WAN / LAN / Physical Interfaces (Direct + Agent unified via rawCall) ──────

func ListWan(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/interfaces/wan-config", queryParamsMap(c), nil)
}

func ListLan(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/interfaces/lan-config", queryParamsMap(c), nil)
}

func ListPhysicalInterfaces(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/interfaces/physical", queryParamsMap(c), nil)
}

// ── DHCP (IPv4 leases, IPv6 clients, Static bindings) ─────────────────────────

func ListDHCPLeases(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/dhcp/clients", queryParamsMap(c), nil)
}

func ListDHCPv6Clients(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/dhcp6/clients", queryParamsMap(c), nil)
}

func ListDHCPStatic(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/dhcp/static", queryParamsMap(c), nil)
}

func AddDHCPStatic(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	m := managerFor(c)
	if m == nil {
		return
	}
	raw, err := m.RawCall(ctx, "POST", "/network/dhcp/static", nil, req, isDryRun(c))
	if err != nil {
		handleRawError(c, err)
		return
	}
	if mp := unwrapMap(raw); mp != nil {
		if id, ok := firstNumeric(mp, "rowid", "id"); ok {
			resp.Success(c, map[string]any{"id": int64(id), "raw": mp})
			return
		}
	}
	writeRawJSON(c, raw)
}

func EditDHCPStatic(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/network/dhcp/static", nil, req)
}

func DeleteDHCPStatic(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "PATCH", "/network/dhcp/static", nil, map[string]any{"id": id, "enabled": "no"})
}

// ── DNS Static → /network/dns/proxy/rules ─────────────────────────────────────

func ListDNSStatic(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/dns/proxy/rules", queryParamsMap(c), nil)
}

func AddDNSStatic(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/network/dns/proxy/rules", nil, req)
}

func EditDNSStatic(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/network/dns/proxy/rules", nil, req)
}

func DeleteDNSStatic(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/network/dns/proxy/rules/"+id, nil, nil)
}

// ── Static Routes → /routing/static-routes ────────────────────────────────────

func ListRouteStatic(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/routing/static-routes", queryParamsMap(c), nil)
}

func AddRouteStatic(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	m := managerFor(c)
	if m == nil {
		return
	}
	raw, err := m.RawCall(ctx, "POST", "/routing/static-routes", nil, req, isDryRun(c))
	if err != nil {
		handleRawError(c, err)
		return
	}
	if mp := unwrapMap(raw); mp != nil {
		if id, ok := firstNumeric(mp, "rowid", "id"); ok {
			resp.Success(c, map[string]any{"id": int64(id), "raw": json.RawMessage(raw)})
			return
		}
	}
	writeRawJSON(c, raw)
}

func EditRouteStatic(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/routing/static-routes", nil, req)
}

func DeleteRouteStatic(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/routing/static-routes/"+id, nil, nil)
}
