package handler

import (
	"context"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── Custom ISP → objects/ip-objects (v4) ──────────────────────────────────────
// v3 custom_isp ("自定义运营商": name + IP list) maps onto v4 IP object groups:
// group_name ← name, group_value:[{ip,comment}] ← the IP list. Verified against
// iKuai 4.0.303 (the v3 /Action/call RPC returns 404; /ip-objects CRUD works).

// ipObject mirrors one row of /ip-objects[ip_data].
type ipObject struct {
	ID         int64                `json:"id"`
	GroupName  string               `json:"group_name"`
	GroupValue []ipObjectEntry      `json:"group_value"`
	RefCount   int                  `json:"ref_count"`
}
type ipObjectEntry struct {
	IP      string `json:"ip"`
	Comment string `json:"comment"`
}

func ListCustomISP(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/ip-objects", queryParamsMap(c), nil)
}

type AddCustomISPReq struct {
	Name    string   `json:"name"`
	IPGroup []string `json:"ip_group"`
	Comment string   `json:"comment"`
}

func AddCustomISP(ctx context.Context, c *app.RequestContext) {
	var req AddCustomISPReq
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if req.Name == "" || len(req.IPGroup) == 0 {
		resp.BadRequest(c, "name and ip_group are required")
		return
	}
	entries := make([]ipObjectEntry, 0, len(req.IPGroup))
	for _, ip := range req.IPGroup {
		entries = append(entries, ipObjectEntry{IP: ip})
	}
	rawCall(ctx, c, "POST", "/ip-objects", nil, map[string]any{
		"group_name":  req.Name,
		"group_value": entries,
		"comment":     req.Comment,
	})
}

func DeleteCustomISP(ctx context.Context, c *app.RequestContext) {
	id := firstIDFromParam(string(c.Param("ids")))
	if id == "" {
		resp.BadRequest(c, "invalid ids")
		return
	}
	rawCall(ctx, c, "DELETE", "/ip-objects/"+id, nil, nil)
}

// ── Stream Domain → routing/domain-rules (v4) ─────────────────────────────────

func ListStreamDomain(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/routing/domain-rules", queryParamsMap(c), nil)
}

type AddStreamDomainReq struct {
	Interface []string `json:"interface"`
	Domains   []string `json:"domains"`
	SrcAddr   string   `json:"src_addr"`
	Comment   string   `json:"comment"`
}

func AddStreamDomain(ctx context.Context, c *app.RequestContext) {
	var req AddStreamDomainReq
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if len(req.Interface) == 0 || len(req.Domains) == 0 {
		resp.BadRequest(c, "interface and domains are required")
		return
	}
	iface := req.Interface[0]
	if req.Comment == "" {
		req.Comment = "ikuai-tools"
	}
	rawCall(ctx, c, "POST", "/routing/domain-rules", nil, map[string]any{
		"enabled":   "yes",
		"tagname":   "ikb_" + iface,
		"interface": iface,
		"src_addr":  req.SrcAddr,
		"domain":    map[string]any{"custom": req.Domains, "object": map[string]any{}},
		"prio":      31,
		"time":      "",
		"comment":   req.Comment,
	})
}

func DeleteStreamDomain(ctx context.Context, c *app.RequestContext) {
	id := firstIDFromParam(string(c.Param("ids")))
	if id == "" {
		resp.BadRequest(c, "invalid ids")
		return
	}
	rawCall(ctx, c, "DELETE", "/routing/domain-rules/"+id, nil, nil)
}

// ── ACL (security group, Direct + Agent unified) ──────────────────────────────

func ListACL(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/security/acl-rules", queryParamsMap(c), nil)
}
func AddACL(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/security/acl-rules", nil, req)
}
func EditACL(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/security/acl-rules", nil, req)
}
func DeleteACL(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/security/acl-rules/"+id, nil, nil)
}

// ── DNAT (network group, Direct + Agent unified) ──────────────────────────────

func ListDNAT(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/network/dnat/rules", queryParamsMap(c), nil)
}
func AddDNAT(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/network/dnat/rules", nil, req)
}
func EditDNAT(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/network/dnat/rules", nil, req)
}
func DeleteDNAT(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/network/dnat/rules/"+id, nil, nil)
}

// ── helpers ───────────────────────────────────────────────────────────────────

func parseIDs(s string) ([]int, error) {
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	ids := make([]int, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, err
		}
		ids = append(ids, n)
	}
	return ids, nil
}

// joinInts returns a comma-separated string of ints, e.g. [1,2,3] -> "1,2,3".
func joinInts(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	return strings.Join(parts, ",")
}
