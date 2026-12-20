package handler

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"
	pkgerrors "github.com/oekit/pkg/errors"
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

func isHTMLErrorBody(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype") || strings.Contains(lower, "<head>")
}

func sanitizeUpstreamError(status int, msg string) string {
	if !isHTMLErrorBody(msg) {
		return msg
	}
	switch status {
	case 404:
		return "路由器不支持该接口 (HTTP 404)"
	case 502, 503:
		return fmt.Sprintf("路由器服务暂不可用 (HTTP %d)", status)
	case 504:
		return "路由器响应超时 (HTTP 504)"
	default:
		if status > 0 {
			return fmt.Sprintf("路由器接口返回异常 (HTTP %d)", status)
		}
		return "路由器接口返回异常"
	}
}

func handleRawError(c *app.RequestContext, err error) {
	if err == nil {
		return
	}
	// Structured BizError short-circuit (single-source oekit/pkg/errors carrier).
	if biz, ok := pkgerrors.AsBizError(err); ok {
		status := biz.StatusCode()
		if status == 0 {
			status = 500
		}
		code := biz.BizCode
		if code == 0 {
			code = 1006
		}
		c.JSON(status, resp.Response{Code: code, Message: sanitizeUpstreamError(status, biz.Message)})
		return
	}

	var apiErr interface {
		error
		HTTPStatus() int
	}
	if stderrors.As(err, &apiErr) {
		st := apiErr.HTTPStatus()
		cleanMsg := sanitizeUpstreamError(st, apiErr.Error())
		switch {
		case st == 401 || st == 403:
			resp.Unauthorized(c, cleanMsg)
		case st == 404:
			resp.NotFound(c, cleanMsg)
		case st >= 400 && st < 500:
			resp.BadRequest(c, cleanMsg)
		case st == 503 || st == 504:
			resp.ErrorWithMessage(c, 1007, cleanMsg)
		default:
			resp.InternalError(c, cleanMsg)
		}
		return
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
		logx.Error("router raw call failed", logx.ErrKey, err)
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
