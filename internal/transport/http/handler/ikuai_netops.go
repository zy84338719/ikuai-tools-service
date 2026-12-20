package handler

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
)

// ── ARP Binding & Anti-Snoop (arp) ───────────────────────────────────────────

func ListARPEntries(ctx context.Context, c *app.RequestContext) {
	kw := strings.TrimSpace(string(c.Query("keyword")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "arp", "show", map[string]any{"TYPE": "total,data", "keyword": kw})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().ListARP(ctx, kw) })
}

func ARPEntryAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "arp", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().ARPAction(ctx, id, act) })
}

// ── Multi-Line DNS Overrides (dns_replace) ───────────────────────────────────

func ListMultiLineDNS(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().ListMultiLineDNS(ctx) })
}

func MultiLineDNSAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "dns_replace", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().MultiLineDNSAction(ctx, id, act) })
}

// ── DHCP Server Pools (dhcp_server) ──────────────────────────────────────────

func ListDHCPServers(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().ListDHCPServers(ctx) })
}

func DHCPServerAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "dhcp_server", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().DHCPServerAction(ctx, id, act) })
}

// ── App-Protocol Flow Breakdown (monitor_app_flow) ───────────────────────────

func GetAppFlowSummary(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().GetAppFlowSummary(ctx) })
}

// ── Web Admin Accounts (webuser) & Cloud Service Binding (register) ──────────

func ListWebAdminUsersFull(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().ListWebAdminUsers(ctx) })
}

func DeleteWebAdminUserFull(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "webuser", "del", map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().DeleteWebAdminUser(ctx, id) })
}

func GetCloudServiceBinding(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.NetOps().GetCloudServiceBinding(ctx) })
}
