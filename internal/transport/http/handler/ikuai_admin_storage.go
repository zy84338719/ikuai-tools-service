package handler

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-api/service"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── API Token Management (/loginManagementApiToken & /apiTokenAdd) ───────────

func ListAPITokens(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "api_tokens", "show", map[string]any{"TYPE": "total,data"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().ListAPITokens(ctx) })
}

func GetAPITokenStatus(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (*service.APITokenStatus, error) { return m.Admin().GetAPITokenStatus(ctx) })
}

func CreateAPIToken(ctx context.Context, c *app.RequestContext) {
	var req service.APITokenCreateRequest
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "api_tokens", "add", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().CreateAPIToken(ctx, req) })
}

func DeleteAPITokens(ctx context.Context, c *app.RequestContext) {
	var req struct {
		IDs []int `json:"ids"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "api_tokens", "del", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().DeleteAPIToken(ctx, req.IDs) })
}

// ── Custom Protocols, Notices, DDNS, Reboot Plans, WOL, Backup, SSL, Firewall, Watchdog

func ListCustomProtocols(ctx context.Context, c *app.RequestContext) {
	page := parseIntQuery(c, "page", 1)
	limit := parseIntQuery(c, "limit", 50)
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "dprotos", "show", map[string]any{"TYPE": "total,data"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().ListCustomProtocols(ctx, page, limit) })
}

func CustomProtocolAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "dprotos", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().CustomProtocolAction(ctx, id, act) })
}

func ListAdvancedCustomProtocols(ctx context.Context, c *app.RequestContext) {
	page := parseIntQuery(c, "page", 1)
	limit := parseIntQuery(c, "limit", 50)
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "dprotos_l7", "show", map[string]any{"TYPE": "total,data"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.Admin().ListAdvancedCustomProtocols(ctx, page, limit)
	})
}

func AdvancedCustomProtocolAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "dprotos_l7", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().AdvancedCustomProtocolAction(ctx, id, act) })
}

func ListNoticeTemplates(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().ListNoticeTemplates(ctx) })
}

func ListNoticeRules(ctx context.Context, c *app.RequestContext) {
	kind := strings.TrimSpace(string(c.Param("kind")))
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().ListNoticeRules(ctx, kind) })
}

func NoticeRuleAction(ctx context.Context, c *app.RequestContext) {
	kind := strings.TrimSpace(string(c.Param("kind")))
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "notice_"+kind, act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().NoticeRuleAction(ctx, kind, id, act) })
}

func ListDDNS(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().ListDDNS(ctx) })
}

func DDNSAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "ddns", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().DDNSAction(ctx, id, act) })
}

func ListRebootPlans(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().ListRebootPlans(ctx) })
}

func RebootPlanAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "reboots", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().RebootPlanAction(ctx, id, act) })
}

func ListRouterWOLDevices(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().ListWOL(ctx) })
}

func WOLAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "wakeup", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().WOLAction(ctx, id, act) })
}

func GetAutoBackup(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().GetAutoBackup(ctx) })
}

func GetSSLCertificate(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().GetSSLCertificate(ctx) })
}

func GetCloudFirewallStatus(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().GetCloudFirewallStatus(ctx) })
}

func GetWatchdog(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Admin().GetWatchdog(ctx) })
}

// ── File Management (/diskManagementFileManagement) ───────────────────────────

func ListManagedFiles(ctx context.Context, c *app.RequestContext) {
	path := strings.TrimSpace(string(c.Query("path")))
	if path == "" {
		path = "/"
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "file_mgmt", "show", map[string]any{"TYPE": "data", "path": path})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Storage().ListFiles(ctx, path) })
}

func CreateManagedDir(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "file_mgmt", "newdir", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.Storage().CreateDir(ctx, req.Path, req.Name)
	})
}

func RemoveManagedFile(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "file_mgmt", "remove", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.Storage().RemoveFile(ctx, req.Path, req.Name)
	})
}

func RenameManagedFile(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Path    string `json:"path"`
		OldName string `json:"old_name"`
		NewName string `json:"new_name"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "file_mgmt", "rename", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.Storage().RenameFile(ctx, req.Path, req.OldName, req.NewName)
	})
}

// ── RAID Management (/diskManagementRaidManagement) ──────────────────────────

func ListRAIDArrays(ctx context.Context, c *app.RequestContext) {
	kw := strings.TrimSpace(string(c.Query("keyword")))
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Storage().ListRAID(ctx, kw) })
}

func UpdateRAIDArray(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	var req struct {
		Comment string `json:"comment"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "raid_mgmt", "edit", map[string]any{"id": id, "comment": req.Comment})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.Storage().UpdateRAID(ctx, id, req.Comment)
	})
}

func DeleteRAIDArray(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "raid_mgmt", "del", map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Storage().DeleteRAID(ctx, id) })
}

// ── App Market (/applicationMarket) ───────────────────────────────────────────

func GetAppMarketStatus(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Storage().AppMarketStatus(ctx) })
}

func ListAppMarket(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Storage().ListAppMarket(ctx) })
}

func AppMarketAction(ctx context.Context, c *app.RequestContext) {
	appID := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "appmarket", act, map[string]any{"appid": appID})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Storage().AppMarketAction(ctx, appID, act) })
}

// ── Double Hot Standby / VRRP (/doubleHotStandby) ────────────────────────────

func GetVRRPConfig(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Storage().GetVRRP(ctx) })
}

func SaveVRRPConfig(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "vrrp_config", "save", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Storage().SaveVRRP(ctx, req) })
}

func VRRPWebSync(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Modules string `json:"modules"`
	}
	_ = c.BindAndValidate(&req)
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "vrrp_config", "websync", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Storage().VRRPWebSync(ctx, req.Modules) })
}

func VRRPPower(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Action string `json:"action"` // start | stop
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	act := strings.ToLower(strings.TrimSpace(req.Action))
	if act != "start" && act != "stop" {
		resp.BadRequest(c, "action must be start or stop")
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "vrrp_config", "vrrp_"+act, map[string]any{})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.Storage().VRRPPower(ctx, act == "start")
	})
}

var _ = http.StatusOK
