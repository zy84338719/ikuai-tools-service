package handler

import (
	"context"
	"strconv"

	"github.com/cloudwego/hertz/pkg/app"
)

// ── Security extras: MAC filter rules & URL filtering (black/keywords/redirect/replace) ──
// All routed through rawCall so both Direct and cross-network Agent routers work seamlessly.

func ListMacRules(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/security/mac-rules", queryParamsMap(c), nil)
}
func AddMacRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/security/mac-rules", nil, req)
}
func EditMacRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/security/mac-rules", nil, req)
}
func DeleteMacRules(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return
	}
	rawCall(ctx, c, "DELETE", "/security/mac-rules/"+id, nil, nil)
}

// URL Blacklist (/security/url-black/rules)
func ListURLBlackRules(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/security/url-black/rules", queryParamsMap(c), nil)
}
func AddURLBlackRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/security/url-black/rules", nil, req)
}
func EditURLBlackRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/security/url-black/rules", nil, req)
}
func PatchURLBlackRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PATCH", "/security/url-black/rules", nil, req)
}
func DeleteURLBlackRules(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return
	}
	rawCall(ctx, c, "DELETE", "/security/url-black/rules/"+id, nil, nil)
}

// URL Keywords (/security/url-keywords/rules)
func ListURLKeywordsRules(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/security/url-keywords/rules", queryParamsMap(c), nil)
}
func AddURLKeywordsRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/security/url-keywords/rules", nil, req)
}
func EditURLKeywordsRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/security/url-keywords/rules", nil, req)
}
func PatchURLKeywordsRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PATCH", "/security/url-keywords/rules", nil, req)
}
func DeleteURLKeywordsRules(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return
	}
	rawCall(ctx, c, "DELETE", "/security/url-keywords/rules/"+id, nil, nil)
}

// URL Redirect (/security/url-redirect/rules)
func ListURLRedirectRules(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/security/url-redirect/rules", queryParamsMap(c), nil)
}
func AddURLRedirectRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/security/url-redirect/rules", nil, req)
}
func EditURLRedirectRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/security/url-redirect/rules", nil, req)
}
func PatchURLRedirectRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PATCH", "/security/url-redirect/rules", nil, req)
}
func DeleteURLRedirectRules(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return
	}
	rawCall(ctx, c, "DELETE", "/security/url-redirect/rules/"+id, nil, nil)
}

// URL Replace (/security/url-replace/rules)
func ListURLReplaceRules(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/security/url-replace/rules", queryParamsMap(c), nil)
}
func AddURLReplaceRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/security/url-replace/rules", nil, req)
}
func EditURLReplaceRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/security/url-replace/rules", nil, req)
}
func PatchURLReplaceRules(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PATCH", "/security/url-replace/rules", nil, req)
}
func DeleteURLReplaceRules(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return
	}
	rawCall(ctx, c, "DELETE", "/security/url-replace/rules/"+id, nil, nil)
}

// Advanced Security & Secondary Route (verified HTTP 200 on live iKuai 4.0.303)
func GetSecurityAdvanced(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/security/advanced/config", queryParamsMap(c), nil)
}
func UpdateSecurityAdvanced(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/security/advanced/config", nil, req)
}
func GetSecuritySecondaryRoute(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/security/secondary-route/config", queryParamsMap(c), nil)
}
func UpdateSecuritySecondaryRoute(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/security/secondary-route/config", nil, req)
}

// ── Routing extras: load-balance / app-protocol rules ─────────────────────────

func ListLoadBalance(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/routing/load-balance-rules", queryParamsMap(c), nil)
}
func AddLoadBalance(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/routing/load-balance-rules", nil, req)
}
func EditLoadBalance(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/routing/load-balance-rules", nil, req)
}
func DeleteLoadBalance(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return
	}
	rawCall(ctx, c, "DELETE", "/routing/load-balance-rules/"+id, nil, nil)
}

func ListAppProtocols(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/routing/app-protocols", queryParamsMap(c), nil)
}
func AddAppProtocols(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "POST", "/routing/app-protocols", nil, req)
}
func EditAppProtocols(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		return
	}
	rawCall(ctx, c, "PUT", "/routing/app-protocols", nil, req)
}
func DeleteAppProtocols(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return
	}
	rawCall(ctx, c, "DELETE", "/routing/app-protocols/"+id, nil, nil)
}
