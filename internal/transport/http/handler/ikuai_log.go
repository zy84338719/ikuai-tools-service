package handler

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── Device Logs (Direct + Agent unified via rawCall) ──────────────────────────

func ListLogNotice(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/notice", queryParamsMap(c), nil)
}
func ListLogSystem(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/system", queryParamsMap(c), nil)
}
func ListLogAuth(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/auth", queryParamsMap(c), nil)
}
func ListLogDhcp(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/dhcp", queryParamsMap(c), nil)
}
func ListLogPppoe(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/pppoe", queryParamsMap(c), nil)
}
func ListLogArp(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/arp", queryParamsMap(c), nil)
}
func ListLogDdns(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/ddns", queryParamsMap(c), nil)
}
func ListLogWebActivity(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/web_activity", queryParamsMap(c), nil)
}
func ListLogUrlVisits(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/url-visits", queryParamsMap(c), nil)
}
func ListLogWireless(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/log/wireless", queryParamsMap(c), nil)
}

// ClearLog forwards DELETE /log/:type to the corresponding iKuai v4 log clear endpoint.
func ClearLog(ctx context.Context, c *app.RequestContext) {
	lt := strings.ToLower(strings.TrimSpace(string(c.Param("type"))))
	switch lt {
	case "notice", "system", "auth", "dhcp", "pppoe", "arp", "ddns", "wireless", "url-visits":
		rawCall(ctx, c, "DELETE", "/log/"+lt, nil, nil)
	case "web", "web-activity", "web_activity":
		rawCall(ctx, c, "DELETE", "/log/web_activity", nil, nil)
	default:
		resp.BadRequest(c, "unsupported log type: "+lt)
	}
}
