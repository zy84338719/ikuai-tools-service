package handler

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
)

// ── System Status, Interfaces & LAN Devices (Direct + Agent unified) ─────────

func GetSystemStatus(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/system", queryParamsMap(c), nil)
}

func GetInterfaces(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/interfaces-status", queryParamsMap(c), nil)
}

func GetLanDevices(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/clients-online", queryParamsMap(c), nil)
}
