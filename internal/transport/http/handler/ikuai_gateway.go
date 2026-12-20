package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

const maxProxyBodyBytes = 2 << 20

func sanitizeProxyPath(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f || raw[i] == ' ' {
			return "", false
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if strings.Contains(trimmed, "://") ||
		strings.Contains(trimmed, "..") ||
		strings.Contains(trimmed, "\\") ||
		strings.Contains(trimmed, "//") {
		return "", false
	}
	clean := path.Clean("/" + strings.TrimLeft(trimmed, "/"))
	if clean == "/" || !strings.HasPrefix(clean, "/") {
		return "", false
	}
	return clean, true
}

// ProxyV4Read proxies validated iKuai v4 GET requests over either Direct mode
// or the paired cross-network ikuai-agent bidirectional stream.
func ProxyV4Read(ctx context.Context, c *app.RequestContext) {
	targetPath, ok := sanitizeProxyPath(string(c.Param("path")))
	if !ok {
		resp.BadRequest(c, "invalid v4 proxy path")
		return
	}
	rawCall(ctx, c, http.MethodGet, targetPath, queryParamsMap(c), nil)
}

// ProxyV4Write proxies validated iKuai v4 write requests (POST/PUT/PATCH/DELETE)
// through RouterGateway (Direct or Agent permission-checked).
func ProxyV4Write(ctx context.Context, c *app.RequestContext) {
	targetPath, ok := sanitizeProxyPath(string(c.Param("path")))
	if !ok {
		resp.BadRequest(c, "invalid v4 proxy path")
		return
	}
	method := strings.ToUpper(string(c.Method()))
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		resp.BadRequest(c, "unsupported v4 write method: "+method)
		return
	}
	var body any
	if stream := c.Request.BodyStream(); stream != nil {
		rawBody, err := io.ReadAll(io.LimitReader(stream, maxProxyBodyBytes+1))
		if err != nil {
			resp.BadRequest(c, "failed to read request body")
			return
		}
		if len(rawBody) > maxProxyBodyBytes {
			resp.BadRequest(c, "request body exceeds 2 MiB limit")
			return
		}
		if trimmed := strings.TrimSpace(string(rawBody)); trimmed != "" {
			if err := json.Unmarshal(rawBody, &body); err != nil {
				resp.BadRequest(c, "invalid JSON body: "+err.Error())
				return
			}
		}
	}
	rawCall(ctx, c, method, targetPath, queryParamsMap(c), body)
}
