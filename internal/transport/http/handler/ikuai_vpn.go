package handler

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── VPN Clients: PPTP / L2TP / OpenVPN (Direct + Agent unified via rawCall) ───

func ListPPTPClients(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/vpn/pptp/clients", queryParamsMap(c), nil)
}
func AddPPTPClient(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/vpn/pptp/clients", nil, req)
}
func EditPPTPClient(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/vpn/pptp/clients", nil, req)
}
func DeletePPTPClient(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/vpn/pptp/clients/"+id, nil, nil)
}

func ListL2TPClients(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/vpn/l2tp/clients", queryParamsMap(c), nil)
}
func AddL2TPClient(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/vpn/l2tp/clients", nil, req)
}
func EditL2TPClient(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/vpn/l2tp/clients", nil, req)
}
func DeleteL2TPClient(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/vpn/l2tp/clients/"+id, nil, nil)
}

func ListOpenVPNClients(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/vpn/openvpn/clients", queryParamsMap(c), nil)
}
func AddOpenVPNClient(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/vpn/openvpn/clients", nil, req)
}
func EditOpenVPNClient(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/vpn/openvpn/clients", nil, req)
}
func DeleteOpenVPNClient(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/vpn/openvpn/clients/"+id, nil, nil)
}
