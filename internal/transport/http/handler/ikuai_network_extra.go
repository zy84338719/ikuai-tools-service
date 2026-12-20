package handler

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── Network extras: DMZ / NAT / QoS(IP,MAC) / VLAN (Direct + Agent unified) ──

func ListDMZ(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/dmz/rules", queryParamsMap(c), nil)
}
func AddDMZ(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/network/dmz/rules", nil, req)
}
func EditDMZ(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/network/dmz/rules", nil, req)
}
func DeleteDMZ(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/network/dmz/rules/"+id, nil, nil)
}

func ListNAT(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/nat/rules", queryParamsMap(c), nil)
}
func AddNAT(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/network/nat/rules", nil, req)
}
func EditNAT(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/network/nat/rules", nil, req)
}
func DeleteNAT(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/network/nat/rules/"+id, nil, nil)
}

func ListQosIP(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/qos/ip", queryParamsMap(c), nil)
}
func AddQosIP(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/network/qos/ip", nil, req)
}
func EditQosIP(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/network/qos/ip", nil, req)
}
func DeleteQosIP(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/network/qos/ip/"+id, nil, nil)
}

func ListQosMac(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/qos/mac", queryParamsMap(c), nil)
}
func AddQosMac(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/network/qos/mac", nil, req)
}
func EditQosMac(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/network/qos/mac", nil, req)
}
func DeleteQosMac(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/network/qos/mac/"+id, nil, nil)
}

func ListVLAN(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/vlan", queryParamsMap(c), nil)
}
func AddVLAN(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/network/vlan", nil, req)
}
func EditVLAN(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/network/vlan", nil, req)
}
