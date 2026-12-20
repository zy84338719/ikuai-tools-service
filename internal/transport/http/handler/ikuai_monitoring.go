package handler

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
)

// ── Monitoring: traffic / topology / connections (Direct + Agent unified) ────

func GetInterfacesTraffic(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/interfaces-traffic", queryParamsMap(c), nil)
}

func GetDownstream(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/downstream", queryParamsMap(c), nil)
}

func GetSwitch(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/switch", queryParamsMap(c), nil)
}

func GetAppTrafficSummary(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/app-traffic-summary", queryParamsMap(c), nil)
}

func GetClientsTrafficSummary(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/clients-traffic-summary", queryParamsMap(c), nil)
}

func GetConnections(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/connections", queryParamsMap(c), nil)
}
