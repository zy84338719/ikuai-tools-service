package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/crypto"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"github.com/zy84338719/ikuai-tools-service/internal/wolbot"
)

var globalWOLManager *wolbot.Manager

// InitWOLManager wires the hot-reloadable WeCom/Bemfa WOL manager with DB-backed
// device lookup and iKuai/UDP wake execution.
func InitWOLManager() {
	wolbot.GlobalTargetsProvider = loadWOLTargets
	globalWOLManager = wolbot.NewManager(func(target wolbot.Target, channel, actor string) (string, error) {
		return ExecuteWOL(context.Background(), WOLRequest{
			DeviceName:  target.Name,
			MAC:         target.MAC,
			RouterName:  target.RouterName,
			BroadcastIP: target.BroadcastIP,
			Port:        target.Port,
			Channel:     channel,
			Actor:       actor,
		})
	}, logx.NewStdLogger("ikuai-wol", logx.WithStdLevel(logx.LevelInfo)))
	reloadWOLManagerFromDB(context.Background())
}

func StopWOLManager() {
	if globalWOLManager != nil {
		globalWOLManager.Stop()
	}
}

// WOLRequest describes a unified Wake-on-LAN request from Web, WeCom, Bemfa, or HA.
type WOLRequest struct {
	DeviceName  string `json:"device_name"`
	MAC         string `json:"mac"`
	RouterName  string `json:"router_name"`
	BroadcastIP string `json:"broadcast_ip"`
	Port        int    `json:"port"`
	Channel     string `json:"channel"`
	Actor       string `json:"actor"`
}

// ExecuteWOL sends a Wake-on-LAN Magic Packet via the bound iKuai router API
// (supports both Direct and cross-network Agent routers) or UDP fallback, and
// persists the audit trail in wol_logs.
func ExecuteWOL(ctx context.Context, req WOLRequest) (string, error) {
	mac := wolbot.NormalizeMAC(req.MAC)
	if mac == "" {
		return "", fmt.Errorf("无效的 MAC 地址: %q", req.MAC)
	}
	if req.Channel == "" {
		req.Channel = "web"
	}

	setting := getOrDefaultWOLSetting(ctx)
	mode := setting.DefaultMode
	if mode == "" {
		mode = "router_then_udp"
	}

	routerName := strings.TrimSpace(req.RouterName)
	if routerName == "" {
		routerName = strings.TrimSpace(setting.DefaultRouter)
	}
	if routerName == "" {
		if m := ikuai.Get(); m != nil {
			routerName = m.Name()
		}
	}

	var (
		method  string
		resMsg  string
		lastErr error
	)

	if mode != "udp_only" && routerName != "" {
		if m := ikuai.GetRegistry().Get(routerName); m != nil && m.IsConnected() {
			callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, err := m.RawCall(callCtx, "POST", "/wakeup:wake_mac", nil, map[string]any{
				"mac": strings.ToUpper(mac),
			}, false)
			cancel()
			if err == nil {
				method = "router_api"
				resMsg = fmt.Sprintf("已通过路由器 %s 发送魔术包", routerName)
			} else {
				lastErr = err
			}
		} else {
			lastErr = fmt.Errorf("路由器 %s 未在线", routerName)
		}
	}

	if method == "" && (mode == "udp_only" || mode == "router_then_udp") {
		if err := wolbot.SendUDPMagicPacket(mac, req.BroadcastIP, req.Port); err == nil {
			method = "udp_magic"
			resMsg = fmt.Sprintf("已通过 UDP 广播发送魔术包至 %s", strings.ToUpper(mac))
			lastErr = nil
		} else {
			lastErr = err
		}
	}

	if db.GetDB() != nil {
		_ = db.GetDB().WithContext(ctx).Create(&model.WOLLog{
			DeviceName: strings.TrimSpace(req.DeviceName),
			MAC:        mac,
			RouterName: routerName,
			Channel:    req.Channel,
			Actor:      strings.TrimSpace(req.Actor),
			Method:     method,
			Success:    lastErr == nil && method != "",
			Message:    firstNonEmpty(resMsg, errText(lastErr)),
		}).Error
	}

	if lastErr != nil {
		return "", lastErr
	}
	if resMsg == "" {
		return "", fmt.Errorf("未找到可用唤醒通道（请检查路由器连接或切换为 UDP 广播模式）")
	}
	return resMsg, nil
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ── Device Roster CRUD ────────────────────────────────────────────────────────

func ListWOLDevices(ctx context.Context, c *app.RequestContext) {
	gdb := db.GetDB()
	var rows []model.WOLDevice
	if gdb != nil {
		_ = gdb.WithContext(ctx).Order("id ASC").Find(&rows).Error
	}
	if rows == nil {
		rows = []model.WOLDevice{}
	}
	resp.Success(c, rows)
}

func CreateWOLDevice(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Name        string `json:"name"`
		MAC         string `json:"mac"`
		RouterName  string `json:"router_name"`
		BroadcastIP string `json:"broadcast_ip"`
		Port        int    `json:"port"`
		Comment     string `json:"comment"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	mac := wolbot.NormalizeMAC(req.MAC)
	if name == "" || mac == "" {
		resp.BadRequest(c, "设备名称和有效 MAC 地址均为必填")
		return
	}
	if req.Port <= 0 {
		req.Port = 9
	}
	row := &model.WOLDevice{
		Name:        name,
		MAC:         mac,
		RouterName:  strings.TrimSpace(req.RouterName),
		BroadcastIP: strings.TrimSpace(req.BroadcastIP),
		Port:        req.Port,
		Comment:     strings.TrimSpace(req.Comment),
	}
	gdb := db.GetDB()
	if gdb == nil {
		resp.InternalError(c, "database not initialized")
		return
	}
	if err := gdb.WithContext(ctx).Create(row).Error; err != nil {
		resp.BadRequest(c, "保存失败（设备名可能已存在）: "+err.Error())
		return
	}
	resp.Success(c, row)
}

func UpdateWOLDevice(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	var req struct {
		Name        string `json:"name"`
		MAC         string `json:"mac"`
		RouterName  string `json:"router_name"`
		BroadcastIP string `json:"broadcast_ip"`
		Port        int    `json:"port"`
		Comment     string `json:"comment"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	gdb := db.GetDB()
	var row model.WOLDevice
	if err := gdb.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		resp.NotFound(c, "设备不存在")
		return
	}
	if strings.TrimSpace(req.Name) != "" {
		row.Name = strings.TrimSpace(req.Name)
	}
	if req.MAC != "" {
		mac := wolbot.NormalizeMAC(req.MAC)
		if mac == "" {
			resp.BadRequest(c, "无效的 MAC 地址")
			return
		}
		row.MAC = mac
	}
	row.RouterName = strings.TrimSpace(req.RouterName)
	row.BroadcastIP = strings.TrimSpace(req.BroadcastIP)
	if req.Port > 0 {
		row.Port = req.Port
	}
	row.Comment = strings.TrimSpace(req.Comment)
	if err := gdb.WithContext(ctx).Save(&row).Error; err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, row)
}

func DeleteWOLDevice(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	gdb := db.GetDB()
	if gdb != nil {
		_ = gdb.WithContext(ctx).Where("id = ?", id).Delete(&model.WOLDevice{}).Error
	}
	resp.Success(c, nil)
}

// ── Wake Trigger & Logs ───────────────────────────────────────────────────────

func WakeWOL(ctx context.Context, c *app.RequestContext) {
	var req struct {
		DeviceID uint   `json:"device_id"`
		Name     string `json:"name"`
		MAC      string `json:"mac"`
		RouterID string `json:"router_id"`
		Actor    string `json:"actor"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if db.GetDB() != nil {
		var dev model.WOLDevice
		var lookupErr error
		switch {
		case req.DeviceID > 0:
			lookupErr = db.GetDB().WithContext(ctx).First(&dev, req.DeviceID).Error
		case strings.TrimSpace(req.MAC) == "" && strings.TrimSpace(req.Name) != "":
			lookupErr = db.GetDB().WithContext(ctx).Where("name = ?", strings.TrimSpace(req.Name)).First(&dev).Error
		}
		if lookupErr == nil && dev.ID > 0 {
			req.Name = dev.Name
			req.MAC = dev.MAC
			if req.RouterID == "" {
				req.RouterID = dev.RouterName
			}
		}
	}
	msg, err := ExecuteWOL(ctx, WOLRequest{
		DeviceName: req.Name,
		MAC:        req.MAC,
		RouterName: req.RouterID,
		Channel:    "web",
		Actor:      req.Actor,
	})
	if err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	resp.Success(c, map[string]any{"message": msg})
}

func ListWOLLogs(ctx context.Context, c *app.RequestContext) {
	gdb := db.GetDB()
	limit := 50
	var rows []model.WOLLog
	if gdb != nil {
		_ = gdb.WithContext(ctx).Order("id DESC").Limit(limit).Find(&rows).Error
	}
	if rows == nil {
		rows = []model.WOLLog{}
	}
	resp.Success(c, rows)
}

// ── Channel Settings (Hot Reload) ─────────────────────────────────────────────

func GetWOLSettings(ctx context.Context, c *app.RequestContext) {
	st := getOrDefaultWOLSetting(ctx)
	var views []wolbot.WeComBotView
	if globalWOLManager != nil {
		snap := globalWOLManager.Status()
		if len(snap.WeComBots) > 0 {
			views = snap.WeComBots
		}
	}
	if len(views) == 0 && st.WeComBotMasks != "" {
		_ = json.Unmarshal([]byte(st.WeComBotMasks), &views)
	}
	if views == nil {
		views = []wolbot.WeComBotView{}
	}
	resp.Success(c, map[string]any{
		"wecom_enabled":     st.WeComEnabled,
		"wecom_bots":        views,
		"wecom_allow_users": st.WeComAllowUsers,
		"wecom_ws_url":      st.WeComWSURL,
		"bemfa_enabled":     st.BemfaEnabled,
		"bemfa_uid":         crypto.Mask(st.BemfaUID),
		"bemfa_uid_set":     st.BemfaUID != "",
		"bemfa_topic":       st.BemfaTopic,
		"bemfa_target_name": st.BemfaTargetName,
		"bemfa_server":      st.BemfaServer,
		"bemfa_port":        st.BemfaPort,
		"bemfa_tls":         st.BemfaTLS,
		"bemfa_proto":       st.BemfaProto,
		"default_router":    st.DefaultRouter,
		"default_mode":      st.DefaultMode,
	})
}

func UpdateWOLSettings(ctx context.Context, c *app.RequestContext) {
	var req struct {
		WeComEnabled    *bool                 `json:"wecom_enabled"`
		WeComBots       []wolbot.WeComBotCred `json:"wecom_bots"`
		WeComAllowUsers *string               `json:"wecom_allow_users"`
		WeComWSURL      *string               `json:"wecom_ws_url"`
		BemfaEnabled    *bool                 `json:"bemfa_enabled"`
		BemfaUID        *string               `json:"bemfa_uid"`
		BemfaTopic      *string               `json:"bemfa_topic"`
		BemfaTargetName *string               `json:"bemfa_target_name"`
		BemfaServer     *string               `json:"bemfa_server"`
		BemfaPort       *int                  `json:"bemfa_port"`
		BemfaTLS        *bool                 `json:"bemfa_tls"`
		BemfaProto      *string               `json:"bemfa_proto"`
		DefaultRouter   *string               `json:"default_router"`
		DefaultMode     *string               `json:"default_mode"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}

	gdb := db.GetDB()
	if gdb == nil {
		resp.InternalError(c, "database not initialized")
		return
	}
	st := getOrDefaultWOLSetting(ctx)

	if req.WeComEnabled != nil {
		st.WeComEnabled = *req.WeComEnabled
	}
	if req.WeComAllowUsers != nil {
		st.WeComAllowUsers = strings.TrimSpace(*req.WeComAllowUsers)
	}
	if req.WeComWSURL != nil {
		st.WeComWSURL = strings.TrimSpace(*req.WeComWSURL)
	}
	if req.WeComBots != nil {
		// Merge existing secrets when UI submits masked placeholders ("****").
		existing := map[string]string{}
		for _, old := range decryptWeComBots(st.WeComBotsJSON) {
			existing[old.BotID] = old.Secret
		}
		merged := make([]wolbot.WeComBotCred, 0, len(req.WeComBots))
		for _, b := range req.WeComBots {
			b.BotID = strings.TrimSpace(b.BotID)
			if b.BotID == "" {
				continue
			}
			b.Label = strings.TrimSpace(b.Label)
			b.Secret = strings.TrimSpace(b.Secret)
			if b.Secret == "" || strings.Contains(b.Secret, "****") {
				if prev, ok := existing[b.BotID]; ok {
					b.Secret = prev
				}
			}
			if b.Secret == "" {
				continue
			}
			merged = append(merged, b)
		}
		raw, _ := json.Marshal(merged)
		sealed, err := crypto.Encrypt(string(raw))
		if err != nil {
			resp.InternalError(c, err.Error())
			return
		}
		st.WeComBotsJSON = sealed

		views := make([]wolbot.WeComBotView, 0, len(merged))
		for _, b := range merged {
			views = append(views, wolbot.WeComBotView{
				Label:      b.Label,
				BotID:      b.BotID,
				SecretMask: crypto.Mask(b.Secret),
			})
		}
		vb, _ := json.Marshal(views)
		st.WeComBotMasks = string(vb)
	}

	if req.BemfaEnabled != nil {
		st.BemfaEnabled = *req.BemfaEnabled
	}
	if req.BemfaUID != nil {
		u := strings.TrimSpace(*req.BemfaUID)
		if u != "" && !strings.Contains(u, "****") {
			st.BemfaUID = u
		}
	}
	if req.BemfaTopic != nil {
		st.BemfaTopic = strings.TrimSpace(*req.BemfaTopic)
	}
	if req.BemfaTargetName != nil {
		st.BemfaTargetName = strings.TrimSpace(*req.BemfaTargetName)
	}
	if req.BemfaServer != nil && strings.TrimSpace(*req.BemfaServer) != "" {
		st.BemfaServer = strings.TrimSpace(*req.BemfaServer)
	}
	if req.BemfaPort != nil && *req.BemfaPort > 0 {
		st.BemfaPort = *req.BemfaPort
	}
	if req.BemfaTLS != nil {
		st.BemfaTLS = *req.BemfaTLS
	}
	if req.BemfaProto != nil {
		st.BemfaProto = strings.TrimSpace(*req.BemfaProto)
	}
	if req.DefaultRouter != nil {
		st.DefaultRouter = strings.TrimSpace(*req.DefaultRouter)
	}
	if req.DefaultMode != nil && strings.TrimSpace(*req.DefaultMode) != "" {
		st.DefaultMode = strings.TrimSpace(*req.DefaultMode)
	}

	st.UpdatedAt = time.Now()
	if st.ID == 0 {
		if err := gdb.WithContext(ctx).Create(&st).Error; err != nil {
			resp.InternalError(c, err.Error())
			return
		}
	} else {
		if err := gdb.WithContext(ctx).Save(&st).Error; err != nil {
			resp.InternalError(c, err.Error())
			return
		}
	}

	reloadWOLManagerFromDB(ctx)
	GetWOLSettings(ctx, c)
}

func TestBemfaWake(ctx context.Context, c *app.RequestContext) {
	if globalWOLManager == nil {
		resp.InternalError(c, "WOL manager not initialized")
		return
	}
	msg, err := globalWOLManager.TriggerBemfaTest()
	if err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	resp.Success(c, map[string]any{"message": msg})
}

func GetWOLStatus(_ context.Context, c *app.RequestContext) {
	if globalWOLManager == nil {
		resp.Success(c, wolbot.StatusSnapshot{})
		return
	}
	resp.Success(c, globalWOLManager.Status())
}

// ── Internal Helpers ──────────────────────────────────────────────────────────

func getOrDefaultWOLSetting(ctx context.Context) model.WOLSetting {
	def := model.WOLSetting{
		BemfaServer: "bemfa.com",
		BemfaPort:   9503,
		BemfaTLS:    true,
		BemfaProto:  "auto",
		DefaultMode: "router_then_udp",
	}
	gdb := db.GetDB()
	if gdb == nil {
		return def
	}
	var st model.WOLSetting
	if err := gdb.WithContext(ctx).First(&st).Error; err != nil {
		return def
	}
	if st.BemfaServer == "" {
		st.BemfaServer = def.BemfaServer
	}
	if st.BemfaPort <= 0 {
		st.BemfaPort = def.BemfaPort
	}
	if st.BemfaProto == "" {
		st.BemfaProto = def.BemfaProto
	}
	if st.DefaultMode == "" {
		st.DefaultMode = def.DefaultMode
	}
	return st
}

func decryptWeComBots(sealed string) []wolbot.WeComBotCred {
	if strings.TrimSpace(sealed) == "" {
		return nil
	}
	plain, err := crypto.Decrypt(sealed)
	if err != nil {
		return nil
	}
	var creds []wolbot.WeComBotCred
	_ = json.Unmarshal([]byte(plain), &creds)
	return creds
}

func loadWOLTargets() []wolbot.Target {
	gdb := db.GetDB()
	if gdb == nil {
		return nil
	}
	var rows []model.WOLDevice
	if err := gdb.Order("id ASC").Find(&rows).Error; err != nil {
		return nil
	}
	out := make([]wolbot.Target, 0, len(rows))
	for _, r := range rows {
		out = append(out, wolbot.Target{
			ID:          r.ID,
			Name:        r.Name,
			MAC:         r.MAC,
			RouterName:  r.RouterName,
			BroadcastIP: r.BroadcastIP,
			Port:        r.Port,
		})
	}
	return out
}

func reloadWOLManagerFromDB(ctx context.Context) {
	if globalWOLManager == nil {
		return
	}
	st := getOrDefaultWOLSetting(ctx)
	globalWOLManager.Reload(wolbot.ChannelSettings{
		WeComEnabled:    st.WeComEnabled,
		WeComBots:       decryptWeComBots(st.WeComBotsJSON),
		WeComAllowUsers: st.WeComAllowUsers,
		WeComWSURL:      st.WeComWSURL,
		Bemfa: wolbot.BemfaConfig{
			Enabled:    st.BemfaEnabled,
			UID:        st.BemfaUID,
			Topic:      st.BemfaTopic,
			TargetName: st.BemfaTargetName,
			Server:     st.BemfaServer,
			Port:       st.BemfaPort,
			TLS:        st.BemfaTLS,
			Proto:      st.BemfaProto,
		},
	})
}
