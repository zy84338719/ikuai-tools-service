package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/gorm"
)

const (
	blockTagPrefix     = "IK_BLK_"
	blockASCIIComment  = "Managed_by_iKuai_Tools"
)

var hexOnlyRe = regexp.MustCompile(`[^0-9a-fA-F]`)

// normalizeMAC converts hyphen/dot/raw MAC forms to lowercase colon format (aa:bb:cc:dd:ee:ff).
func normalizeMAC(raw string) string {
	hex := strings.ToLower(hexOnlyRe.ReplaceAllString(strings.TrimSpace(raw), ""))
	if len(hex) != 12 {
		return ""
	}
	parts := make([]string, 6)
	for i := 0; i < 6; i++ {
		parts[i] = hex[i*2 : i*2+2]
	}
	return strings.Join(parts, ":")
}

// blockRuleTag builds an iKuai-safe ASCII rule tagname (no colons/spaces).
func blockRuleTag(mac string) string {
	clean := strings.ToUpper(strings.ReplaceAll(mac, ":", ""))
	if len(clean) > 6 {
		clean = clean[len(clean)-6:]
	}
	return blockTagPrefix + clean
}

// ── Health Check (路由体检) & Web Homepage Aggregation ────────────────────────

func GetHealthScore(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}

	hpRaw, _ := m.RawCall(ctx, "GET", "/homepage", map[string]string{"TYPE": "comprehensive_health"}, nil, false)
	chkRaw, _ := m.RawCall(ctx, "GET", "/iksyscheck", map[string]string{"TYPE": "data"}, nil, false)
	sysRaw, _ := m.RawCall(ctx, "GET", "/homepage", map[string]string{"TYPE": "sysstat"}, nil, false)

	hp := unwrapMap(hpRaw)
	chk := unwrapMap(chkRaw)
	sysStat := unwrapMap(sysRaw)

	score := -1
	abnormal := 0
	lastCheck := ""

	for _, src := range []map[string]any{chk, hp} {
		if src == nil {
			continue
		}
		if v, ok := firstNumeric(src, "score", "total_score", "health_score"); ok {
			score = int(v)
		}
		if v, ok := firstNumeric(src, "abnormal_count", "error_count", "bad_count"); ok {
			abnormal = int(v)
		}
		if s := firstStr(src, "check_time", "last_time", "time", "update_time"); s != "" {
			lastCheck = s
		}
	}

	resp.Success(c, map[string]any{
		"score":           score,
		"abnormal_count":  abnormal,
		"last_check_time": lastCheck,
		"sysstat":         sysStat,
		"detail":          chk,
		"homepage_health": hp,
	})
}

func RunHealthCheck(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	rawCall(ctx, c, "POST", "/iksyscheck:start", nil, map[string]any{})
}

func GetHomepage(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	types := []string{
		"sysstat",
		"terminal",
		"app_flow",
		"comprehensive_health",
		"connection_current",
		"wlan_health_overview",
	}
	result := map[string]any{}
	for _, t := range types {
		raw, err := m.RawCall(ctx, "GET", "/homepage", map[string]string{"TYPE": t}, nil, false)
		if err == nil {
			result[t] = parseJSONAny(string(raw))
		} else {
			result[t] = map[string]any{}
		}
	}
	// Per-WAN link quality (latency / jitter / packet loss).
	wans := discoverWANNames(ctx, m)
	wanQuality := map[string]any{}
	for _, w := range wans {
		qRaw, err := m.RawCall(ctx, "GET", "/homepage", map[string]string{
			"TYPE":               "wan_quality_history",
			"quality_interface":  w,
		}, nil, false)
		if err == nil {
			wanQuality[w] = parseJSONAny(string(qRaw))
		}
	}
	result["wan_quality"] = wanQuality
	result["wans"] = wans
	resp.Success(c, result)
}

func discoverWANNames(ctx context.Context, m *ikuai.Manager) []string {
	raw, err := m.RawCall(ctx, "GET", "/interfaces/wan-config", nil, nil, false)
	if err != nil {
		return []string{"wan1"}
	}
	obj := unwrapMap(raw)
	var names []string
	for _, listKey := range []string{"data", "results"} {
		if arr, ok := obj[listKey].([]any); ok {
			for _, item := range arr {
				if mp, ok := item.(map[string]any); ok {
					if n := firstStr(mp, "interface", "name"); n != "" {
						names = append(names, n)
					}
				}
			}
		}
	}
	if len(names) == 0 {
		return []string{"wan1"}
	}
	return names
}

// ── Hardware, Disks, Message Center & Presence Events ─────────────────────────

func GetHardwareInfo(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	hw, _ := m.RawCall(ctx, "GET", "/hardwareinfo", nil, nil, false)
	disks, _ := m.RawCall(ctx, "GET", "/disk_mgmt", nil, nil, false)
	fw, _ := m.RawCall(ctx, "GET", "/firewall", map[string]string{"TYPE": "status"}, nil, false)
	vrrp, _ := m.RawCall(ctx, "GET", "/vrrp_config", nil, nil, false)
	wd, _ := m.RawCall(ctx, "GET", "/watchdog", nil, nil, false)

	resp.Success(c, map[string]any{
		"hardware": parseJSONAny(string(hw)),
		"disks":    parseJSONAny(string(disks)),
		"firewall": parseJSONAny(string(fw)),
		"vrrp":     parseJSONAny(string(vrrp)),
		"watchdog": parseJSONAny(string(wd)),
	})
}

func GetToolsEvents(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	msgs, _ := m.RawCall(ctx, "GET", "/msgcenter", map[string]string{
		"TYPE": "total,data", "ORDER_BY": "id", "ORDER": "desc", "LIMIT": "30",
	}, nil, false)
	presence, _ := m.RawCall(ctx, "GET", "/audit_terminal_log", map[string]string{
		"TYPE": "total,data", "ORDER_BY": "id", "ORDER": "desc", "LIMIT": "30",
	}, nil, false)
	offline, _ := m.RawCall(ctx, "GET", "/monitoring/clients-offline", map[string]string{"limit": "30"}, nil, false)

	resp.Success(c, map[string]any{
		"messages":        parseJSONAny(string(msgs)),
		"presence_events": parseJSONAny(string(presence)),
		"offline_clients": parseJSONAny(string(offline)),
	})
}

// ── Toolbox: Speedtest, Wake-on-LAN, WAN Reconnect, Advanced Switches ─────────

func GetSpeedtest(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.Tools().GetSpeedtestInfo(ctx)
	})
}

func StartSpeedtest(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Interface string `json:"interface"`
	}
	_ = c.BindAndValidate(&req)
	iface := strings.TrimSpace(req.Interface)
	if iface == "" {
		iface = "wan1"
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "speedtest", "start", map[string]any{"interface": iface})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.Tools().StartSpeedtest(ctx, []string{iface})
	})
}

func WakeOnLAN(ctx context.Context, c *app.RequestContext) {
	var req struct {
		MAC string `json:"mac"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	mac := normalizeMAC(req.MAC)
	if mac == "" {
		resp.BadRequest(c, "invalid MAC address")
		return
	}
	// Resolve bound device name if MAC is in WOL roster for clear audit logs.
	devName := mac
	routerName := routerIDFromCtx(c)
	if db.GetDB() != nil {
		var dev model.WOLDevice
		if err := db.GetDB().WithContext(ctx).Where("mac = ?", mac).First(&dev).Error; err == nil {
			devName = dev.Name
			if routerName == "" {
				routerName = dev.RouterName
			}
		}
	}
	msg, err := ExecuteWOL(ctx, WOLRequest{
		DeviceName: devName,
		MAC:        mac,
		RouterName: routerName,
		Channel:    "ha",
		Actor:      "HomeAssistant",
	})
	if err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, map[string]any{"message": msg})
}

func ReconnectWAN(ctx context.Context, c *app.RequestContext) {
	var req struct {
		InterfaceID int `json:"interface_id"`
	}
	_ = c.BindAndValidate(&req)
	if req.InterfaceID <= 0 {
		req.InterfaceID = 1
	}
	rawCall(ctx, c, "POST", "/wan:link_pppoe_reconnect", nil, map[string]any{
		"id": req.InterfaceID,
	})
}

func GetToolSwitches(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	upnpCfg, _ := m.RawCall(ctx, "GET", "/upnpd", nil, nil, false)
	upnpLeases, _ := m.RawCall(ctx, "GET", "/upnpd_leases", nil, nil, false)
	arpCfg, _ := m.RawCall(ctx, "GET", "/arp", nil, nil, false)
	scCfg, _ := m.RawCall(ctx, "GET", "/stream_control", nil, nil, false)
	dnatCfg, _ := m.RawCall(ctx, "GET", "/network/dnat/rules", map[string]string{"limit": "100"}, nil, false)

	upnpMap := unwrapMap(upnpCfg)
	arpMap := unwrapMap(arpCfg)
	scMap := unwrapMap(scCfg)

	arpVal := arpMap["arp_filter"]
	if arpVal == nil {
		arpVal = arpMap["enabled"]
	}

	resp.Success(c, map[string]any{
		"upnp_enabled":           isTruthyEnabled(upnpMap["enabled"]),
		"upnp_leases":            parseJSONAny(string(upnpLeases)),
		"arp_filter_enabled":     isTruthyEnabled(arpVal),
		"stream_control_enabled": isTruthyEnabled(scMap["enabled"]),
		"dnat_rules":             parseJSONAny(string(dnatCfg)),
	})
}

func UpdateToolSwitch(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	var req struct {
		Target  string `json:"target"` // upnp | arp_filter | stream_control | dnat
		Enabled bool   `json:"enabled"`
		RuleID  int64  `json:"rule_id,omitempty"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	enStr := "no"
	if req.Enabled {
		enStr = "yes"
	}
	switch strings.ToLower(strings.TrimSpace(req.Target)) {
	case "upnp":
		rawCall(ctx, c, "PUT", "/upnpd", nil, map[string]any{"enabled": enStr})
	case "arp_filter":
		rawCall(ctx, c, "PUT", "/arp", nil, map[string]any{"arp_filter": enStr})
	case "stream_control":
		rawCall(ctx, c, "PUT", "/stream_control", nil, map[string]any{"enabled": enStr})
	case "dnat":
		if req.RuleID <= 0 {
			resp.BadRequest(c, "rule_id is required for dnat toggle")
			return
		}
		rawCall(ctx, c, "PATCH", fmt.Sprintf("/network/dnat/rules/%d", req.RuleID), nil, map[string]any{"enabled": enStr})
	default:
		resp.BadRequest(c, "unsupported switch target: "+req.Target)
	}
}

// ── Timed Client Block / Auto-Unblock (定时封禁与自动解封) ────────────────────

func BlockClientTimed(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	var req struct {
		MAC        string `json:"mac"`
		ClientName string `json:"client_name"`
		Minutes    int    `json:"minutes"` // 0 = permanent, >0 = auto-unblock after N minutes
		Reason     string `json:"reason"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	mac := normalizeMAC(req.MAC)
	if mac == "" {
		resp.BadRequest(c, "invalid MAC address")
		return
	}
	if req.Minutes < 0 || req.Minutes > 43200 {
		resp.BadRequest(c, "minutes must be between 0 (permanent) and 43200 (30 days)")
		return
	}

	// Safety guard (matching MarcPolaris/iKuai-Router): verify blacklist mode before adding block rule.
	if modeRaw, err := m.RawCall(ctx, "GET", "/security/mac-mode", nil, nil, false); err == nil {
		modeObj := unwrapMap(modeRaw)
		if v, ok := firstNumeric(modeObj, "mode"); ok && int(v) != 0 {
			resp.BadRequest(c, "当前路由器处于 MAC 白名单模式，封禁操作会产生相反效果；请先切换为黑名单模式后再封禁")
			return
		}
	}

	tag := blockRuleTag(mac)
	// Remove any previous active rule with the same tag first to avoid duplicates.
	_ = deleteMACRulesByTag(ctx, m, tag)

	// Create MAC rule on router (ASCII-only comment to satisfy iKuai firmware validation).
	createBody := map[string]any{
		"enabled": "yes",
		"tagname": tag,
		"mac":     mac,
		"comment": blockASCIIComment,
	}
	createRaw, err := m.RawCall(ctx, "POST", "/security/mac-rules", nil, createBody, false)
	if err != nil {
		handleRawError(c, err)
		return
	}
	var ruleID int64
	if mp := unwrapMap(createRaw); mp != nil {
		if id, ok := firstNumeric(mp, "rowid", "id"); ok {
			ruleID = int64(id)
		}
	}

	var expiresAt *time.Time
	if req.Minutes > 0 {
		t := time.Now().Add(time.Duration(req.Minutes) * time.Minute)
		expiresAt = &t
	}

	// Mark prior active DB rows for the same MAC as replaced.
	gdb := db.GetDB()
	var rec *model.TimedClientBlock
	if gdb != nil {
		now := time.Now()
		_ = gdb.WithContext(ctx).Model(&model.TimedClientBlock{}).
			Where("router_name = ? AND mac = ? AND status = ?", m.Name(), mac, "active").
			Updates(map[string]any{"status": "unblocked", "closed_at": &now}).Error

		row := &model.TimedClientBlock{
			RouterName: m.Name(),
			MAC:        mac,
			ClientName: strings.TrimSpace(req.ClientName),
			RuleTag:    tag,
			RuleID:     ruleID,
			Minutes:    req.Minutes,
			ExpiresAt:  expiresAt,
			Status:     "active",
			Reason:     strings.TrimSpace(req.Reason),
		}
		if err := gdb.WithContext(ctx).Create(row).Error; err == nil {
			rec = row
		}
	}

	resp.Success(c, map[string]any{
		"mac":       mac,
		"rule_tag":  tag,
		"rule_id":   ruleID,
		"minutes":   req.Minutes,
		"expires_at": expiresAt,
		"record":    rec,
	})
}

func UnblockClientTimed(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	var req struct {
		MAC string `json:"mac"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	mac := normalizeMAC(req.MAC)
	if mac == "" {
		resp.BadRequest(c, "invalid MAC address")
		return
	}
	tag := blockRuleTag(mac)
	if err := deleteMACRulesByTag(ctx, m, tag); err != nil {
		handleRawError(c, err)
		return
	}
	if gdb := db.GetDB(); gdb != nil {
		now := time.Now()
		_ = gdb.WithContext(ctx).Model(&model.TimedClientBlock{}).
			Where("router_name = ? AND mac = ? AND status = ?", m.Name(), mac, "active").
			Updates(map[string]any{"status": "unblocked", "closed_at": &now}).Error
	}
	resp.Success(c, map[string]any{"mac": mac, "unblocked": true})
}

func ListTimedBlocks(ctx context.Context, c *app.RequestContext) {
	routerName := routerIDFromCtx(c)
	gdb := db.GetDB()
	var rows []model.TimedClientBlock
	if gdb != nil {
		q := gdb.WithContext(ctx).Order("id DESC").Limit(100)
		if routerName != "" {
			q = q.Where("router_name = ?", routerName)
		}
		_ = q.Find(&rows).Error
	}
	resp.Success(c, rows)
}

// ExpireTimedClientBlocks runs every minute under oekit/timertask to automatically
// unblock expired temporary client blocks on both Direct and Agent routers.
func ExpireTimedClientBlocks(ctx context.Context) error {
	gdb := db.GetDB()
	if gdb == nil {
		return nil
	}
	var due []model.TimedClientBlock
	if err := gdb.WithContext(ctx).
		Where("status = ? AND expires_at IS NOT NULL AND expires_at <= ?", "active", time.Now()).
		Limit(50).
		Find(&due).Error; err != nil {
		return err
	}
	for _, blk := range due {
		m := ikuai.GetRegistry().Get(blk.RouterName)
		if m == nil || !m.IsConnected() {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := deleteMACRulesByTag(callCtx, m, blk.RuleTag)
		cancel()
		if err != nil {
			logx.Warn("auto-unblock expired block failed", "router", blk.RouterName, "mac", blk.MAC, "err", err)
			continue
		}
		now := time.Now()
		_ = gdb.WithContext(ctx).Model(&model.TimedClientBlock{}).
			Where("id = ?", blk.ID).
			Updates(map[string]any{"status": "expired", "closed_at": &now}).Error
		logx.Info("auto-unblocked expired client MAC", "router", blk.RouterName, "mac", blk.MAC, "tag", blk.RuleTag)
	}
	return nil
}

func deleteMACRulesByTag(ctx context.Context, m *ikuai.Manager, tag string) error {
	raw, err := m.RawCall(ctx, "GET", "/security/mac-rules", map[string]string{"filter": "tagname==" + tag}, nil, false)
	if err != nil {
		return err
	}
	var items []map[string]any
	_ = json.Unmarshal(raw, &items)
	for _, it := range items {
		if firstStr(it, "tagname", "name") != tag {
			continue
		}
		if id, ok := firstNumeric(it, "id"); ok && id > 0 {
			if _, err := m.RawCall(ctx, "DELETE", fmt.Sprintf("/security/mac-rules/%d", int64(id)), nil, nil, false); err != nil {
				return err
			}
		}
	}
	// Also clean up any legacy rule stored by ID if present.
	if db.GetDB() != nil {
		var old model.TimedClientBlock
		if err := db.GetDB().WithContext(ctx).Where("router_name = ? AND rule_tag = ? AND rule_id > 0", m.Name(), tag).Order("id DESC").First(&old).Error; err == nil {
			_ = db.GetDB().WithContext(ctx).Where("id = ?", old.ID).Update("rule_id", 0).Error
		}
	}
	return nil
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func unwrapMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func firstNumeric(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch n := v.(type) {
		case float64:
			return n, true
		case int:
			return float64(n), true
		case int64:
			return float64(n), true
		case string:
			var f float64
			if _, err := fmt.Sscanf(strings.TrimSpace(n), "%f", &f); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func isTruthyEnabled(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0
	case int:
		return t != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		return s == "yes" || s == "true" || s == "1" || s == "enable" || s == "enabled" || s == "open"
	default:
		return false
	}
}

var _ = gorm.ErrRecordNotFound
