package handler

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ProxyV4Read proxies arbitrary iKuai v4 GET requests over either Direct mode
// or the paired cross-network ikuai-agent bidirectional stream.
func ProxyV4Read(ctx context.Context, c *app.RequestContext) {
	rest := strings.TrimPrefix(string(c.Param("path")), "/")
	targetPath := "/" + rest
	rawCall(ctx, c, "GET", targetPath, queryParamsMap(c), nil)
}

// ProxyV4Write proxies whitelisted iKuai v4 write requests (POST/PUT/PATCH/DELETE)
// through RouterGateway (Direct or Agent permission-checked).
func ProxyV4Write(ctx context.Context, c *app.RequestContext) {
	rest := strings.TrimPrefix(string(c.Param("path")), "/")
	targetPath := "/" + rest
	method := strings.ToUpper(string(c.Method()))
	var body any
	if rawBody, err := io.ReadAll(io.LimitReader(c.Request.BodyStream(), 4<<20)); err == nil && len(strings.TrimSpace(string(rawBody))) > 0 {
		if err := json.Unmarshal(rawBody, &body); err != nil {
			resp.BadRequest(c, "invalid JSON body: "+err.Error())
			return
		}
	}
	rawCall(ctx, c, method, targetPath, queryParamsMap(c), body)
}
