package handler

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── System operations (Direct + Agent unified via rawCall) ───────────────────

func ListBackup(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/backup", queryParamsMap(c), nil)
}
func CreateBackup(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "POST", "/system/backup", nil, map[string]any{})
}
func DeleteBackup(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/system/backup/"+id, nil, nil)
}
func RestoreBackup(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/system/backup:restore", nil, req)
}
func GetBackupAuto(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/backup-auto", queryParamsMap(c), nil)
}
func UpdateBackupAuto(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/system/backup-auto", nil, req)
}

func ListUpgrade(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/upgrade", queryParamsMap(c), nil)
}
func CheckUpgrade(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "POST", "/system/upgrade:check", nil, map[string]any{})
}
func StartUpgrade(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	_ = c.BindAndValidate(&req)
	if req == nil {
		req = map[string]any{}
	}
	rawCall(ctx, c, "POST", "/system/upgrade:start", nil, req)
}
func GetUpgradeStatus(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/upgrade:status", queryParamsMap(c), nil)
}

func ListRebootSchedules(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/reboot-schedules", queryParamsMap(c), nil)
}
func AddRebootSchedule(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/system/reboot-schedules", nil, req)
}
func EditRebootSchedule(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/system/reboot-schedules", nil, req)
}
func DeleteRebootSchedule(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/system/reboot-schedules/"+id, nil, nil)
}

func GetRemoteAccess(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/remote-access", queryParamsMap(c), nil)
}
func UpdateRemoteAccess(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/system/remote-access", nil, req)
}

func GetDisks(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/disks", queryParamsMap(c), nil)
}

func ListWebAdminAccounts(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/web-admin/accounts", queryParamsMap(c), nil)
}
func AddWebAdminAccount(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/system/web-admin/accounts", nil, req)
}
func DeleteWebAdminAccount(ctx context.Context, c *app.RequestContext) {
	id := string(c.Param("id"))
	if id == "" {
		resp.BadRequest(c, "invalid id")
		return
	}
	rawCall(ctx, c, "DELETE", "/system/web-admin/accounts/"+id, nil, nil)
}

// Basic config / ALG / Kernel params (verified HTTP 200 on live iKuai 4.0.303)
func GetSystemBasicConfig(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/basic/config", queryParamsMap(c), nil)
}
func UpdateSystemBasicConfig(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/system/basic/config", nil, req)
}

func GetSystemALG(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/alg", queryParamsMap(c), nil)
}
func UpdateSystemALG(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/system/alg", nil, req)
}

func GetSystemKernelParams(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/system/kernel-params", queryParamsMap(c), nil)
}
func UpdateSystemKernelParams(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/system/kernel-params", nil, req)
}

// Advanced services (FTP / Samba / SNMPD — exact v4.0.303 paths)
func GetAdvancedServiceFTP(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/advanced-service/ftp-config", queryParamsMap(c), nil)
}
func UpdateAdvancedServiceFTP(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/advanced-service/ftp-config", nil, req)
}
func GetAdvancedServiceSamba(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/advanced-service/samba-config", queryParamsMap(c), nil)
}
func UpdateAdvancedServiceSamba(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/advanced-service/samba-config", nil, req)
}
func GetAdvancedServiceSNMP(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/advanced-service/snmpd-config", queryParamsMap(c), nil)
}
func UpdateAdvancedServiceSNMP(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "PUT", "/advanced-service/snmpd-config", nil, req)
}
