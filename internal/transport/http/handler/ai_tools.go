package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/google/uuid"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

type PendingAction struct {
	ID        string         `json:"id"`
	SessionID string         `json:"session_id"`
	RouterID  string         `json:"router_id"`
	ToolName  string         `json:"tool_name"`
	Title     string         `json:"title"`
	Summary   string         `json:"summary"`
	Params    map[string]any `json:"params"`
	Status    string         `json:"status"` // pending | executing | executed | rejected | failed | expired
	Result    string         `json:"result,omitempty"`
	Error     string         `json:"error,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	ExpiresAt time.Time      `json:"expires_at"`
	DecidedAt *time.Time     `json:"decided_at,omitempty"`
}

var (
	pendingActionsMu sync.RWMutex
	pendingActions   = map[string]*PendingAction{}
)

const pendingActionTTL = 15 * time.Minute

func savePendingAction(a *PendingAction) {
	pendingActionsMu.Lock()
	defer pendingActionsMu.Unlock()
	now := time.Now()
	for _, v := range pendingActions {
		if now.After(v.ExpiresAt) && v.Status == "pending" {
			v.Status = "expired"
		}
	}
	if len(pendingActions) > 200 {
		cutoff := now.Add(-30 * time.Minute)
		for key, v := range pendingActions {
			if v.CreatedAt.Before(cutoff) {
				delete(pendingActions, key)
			}
		}
	}
	pendingActions[a.ID] = a
}

func getPendingAction(id string) *PendingAction {
	pendingActionsMu.RLock()
	defer pendingActionsMu.RUnlock()
	a, ok := pendingActions[id]
	if !ok {
		return nil
	}
	cp := *a
	if cp.Params != nil {
		cp.Params = cloneMap(cp.Params)
	}
	return &cp
}

func listPendingActions(sessionID, routerID string) []PendingAction {
	pendingActionsMu.RLock()
	defer pendingActionsMu.RUnlock()
	now := time.Now()
	out := make([]PendingAction, 0, len(pendingActions))
	for _, a := range pendingActions {
		if sessionID != "" && a.SessionID != sessionID {
			continue
		}
		if routerID != "" && a.RouterID != routerID {
			continue
		}
		cp := *a
		if now.After(cp.ExpiresAt) && cp.Status == "pending" {
			cp.Status = "expired"
		}
		out = append(out, cp)
	}
	return out
}

func cloneMap(in map[string]any) map[string]any {
	b, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// aiToolDefinitions returns the OpenAI-compatible tool schema exposed to the AI assistant.
func aiToolDefinitions() []map[string]any {
	fn := func(name, desc string, props map[string]any, required []string) map[string]any {
		p := map[string]any{
			"type":       "object",
			"properties": props,
		}
		if len(required) > 0 {
			p["required"] = required
		}
		return map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        name,
				"description": desc,
				"parameters":  p,
			},
		}
	}
	strProp := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	intProp := func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

	return []map[string]any{
		// Read-only tools (auto-executed inside the multi-turn loop)
		fn("get_overview", "获取当前路由器的实时总览（CPU/内存/连接数/在线终端统计/接口速率）", map[string]any{}, nil),
		fn("list_online_clients", "查询当前在线 IPv4 终端列表（IP、MAC、主机名、上下行流量、连接数）", map[string]any{
			"limit": intProp("返回条数，默认 50"),
		}, nil),
		fn("list_port_mappings", "查询当前路由器的 DNAT 端口映射规则列表", map[string]any{}, nil),
		fn("list_docker_containers", "查询路由器上运行的 Docker 容器列表与运行状态", map[string]any{}, nil),
		fn("list_wol_devices", "查询已录入的远程开机 (WOL) 设备列表", map[string]any{}, nil),
		fn("get_health_score", "获取路由器综合健康分与异常体检项", map[string]any{}, nil),

		// Write-proposal tools (require explicit human confirmation via UI card!)
		fn("block_client", "提议封禁指定 MAC 地址的终端（需用户确认后才会下发到路由器）", map[string]any{
			"mac":     strProp("终端 MAC 地址，例如 aa:bb:cc:dd:ee:ff"),
			"minutes": intProp("封禁时长（分钟），0 表示永久封禁，默认 60"),
			"reason":  strProp("封禁原因说明"),
		}, []string{"mac"}),
		fn("unblock_client", "提议解封指定 MAC 地址的终端（需用户确认）", map[string]any{
			"mac": strProp("终端 MAC 地址"),
		}, []string{"mac"}),
		fn("kick_client", "提议将在线终端踢下线（需用户确认）", map[string]any{
			"ip_addr": strProp("终端 IP 地址"),
			"mac":     strProp("终端 MAC 地址（可选）"),
		}, []string{"ip_addr"}),
		fn("wake_wol", "提议发送 Wake-on-LAN 魔术包唤醒指定设备（需用户确认）", map[string]any{
			"device": strProp("已登记的设备名称"),
			"mac":    strProp("目标设备 MAC 地址（如果未传 device 则必填）"),
		}, nil),
		fn("create_port_mapping", "提议新增一条 DNAT 端口映射规则（需用户确认）", map[string]any{
			"wan_port": strProp("外部端口，例如 8080"),
			"lan_addr": strProp("内网目标 IP，例如 10.10.30.29"),
			"lan_port": strProp("内网目标端口，例如 80"),
			"protocol": strProp("协议：tcp | udp | tcp+udp，默认 tcp+udp"),
			"comment":  strProp("备注说明"),
		}, []string{"wan_port", "lan_addr", "lan_port"}),
		fn("reconnect_wan", "提议重拨指定 WAN 接口（需用户确认）", map[string]any{
			"interface_id": intProp("WAN 接口 ID，默认 1"),
		}, nil),
	}
}

func isWriteAITool(name string) bool {
	switch name {
	case "block_client", "unblock_client", "kick_client", "wake_wol", "create_port_mapping", "reconnect_wan":
		return true
	default:
		return false
	}
}

// executeReadTool executes a read-only tool directly against the active router or DB.
func executeReadTool(ctx context.Context, routerName, toolName, argsJSON string) (string, error) {
	m := ikuai.GetRegistry().Get(routerName)
	switch toolName {
	case "get_overview":
		if m == nil {
			return "", fmt.Errorf("router %q not found", routerName)
		}
		b, err := buildOverviewPayload(ctx, m)
		if err != nil {
			return "", err
		}
		if len(b) > 8000 {
			return string(b[:8000]) + "...(truncated)", nil
		}
		return string(b), nil

	case "list_online_clients":
		if m == nil {
			return "", fmt.Errorf("router %q not found", routerName)
		}
		limit := "50"
		var args struct {
			Limit int `json:"limit"`
		}
		if json.Unmarshal([]byte(argsJSON), &args) == nil && args.Limit > 0 && args.Limit <= 200 {
			limit = strconv.Itoa(args.Limit)
		}
		raw, err := m.RawCall(ctx, "GET", "/monitoring/clients-online", map[string]string{"limit": limit}, nil, false)
		if err != nil {
			return "", err
		}
		if len(raw) > 8000 {
			return string(raw[:8000]) + "...(truncated)", nil
		}
		return string(raw), nil

	case "list_port_mappings":
		if m == nil {
			return "", fmt.Errorf("router %q not found", routerName)
		}
		raw, err := m.RawCall(ctx, "GET", "/network/dnat/rules", map[string]string{"limit": "100"}, nil, false)
		if err != nil {
			return "", err
		}
		if len(raw) > 8000 {
			return string(raw[:8000]) + "...(truncated)", nil
		}
		return string(raw), nil

	case "list_docker_containers":
		if m == nil {
			return "", fmt.Errorf("router %q not found", routerName)
		}
		raw, err := m.RawCall(ctx, "GET", "/docker/containers", map[string]string{"limit": "100"}, nil, false)
		if err != nil {
			return "", err
		}
		if len(raw) > 8000 {
			return string(raw[:8000]) + "...(truncated)", nil
		}
		return string(raw), nil

	case "list_wol_devices":
		gdb := db.GetDB()
		var devices []model.WOLDevice
		if gdb != nil {
			_ = gdb.WithContext(ctx).Find(&devices).Error
		}
		b, _ := json.Marshal(devices)
		return string(b), nil

	case "get_health_score":
		if m == nil {
			return "", fmt.Errorf("router %q not found", routerName)
		}
		hpRaw, _ := m.RawCall(ctx, "GET", "/homepage", map[string]string{"TYPE": "comprehensive_health"}, nil, false)
		chkRaw, _ := m.RawCall(ctx, "GET", "/iksyscheck", map[string]string{"TYPE": "data"}, nil, false)
		b, _ := json.Marshal(map[string]any{
			"homepage_health": parseJSONAny(string(hpRaw)),
			"check_detail":    parseJSONAny(string(chkRaw)),
		})
		return string(b), nil

	default:
		return "", fmt.Errorf("unknown read tool: %s", toolName)
	}
}

// proposeWriteTool creates a PendingAction awaiting explicit user confirmation.
func proposeWriteTool(sessionID, routerName, toolName, argsJSON string) (*PendingAction, error) {
	params := map[string]any{}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &params); err != nil {
			return nil, fmt.Errorf("invalid tool arguments: %w", err)
		}
	}

	var title, summary string
	switch toolName {
	case "block_client":
		mac := normalizeMAC(fmt.Sprint(params["mac"]))
		if mac == "" {
			return nil, fmt.Errorf("block_client requires valid mac")
		}
		params["mac"] = mac
		mins := int(anyNum(params["minutes"]))
		params["minutes"] = mins
		reason, _ := params["reason"].(string)
		dur := "永久封禁"
		if mins > 0 {
			dur = fmt.Sprintf("封禁 %d 分钟（到期自动解封）", mins)
		}
		title = fmt.Sprintf("封禁终端 %s", mac)
		summary = dur
		if reason != "" {
			summary += " · 原因：" + reason
		}

	case "unblock_client":
		mac := normalizeMAC(fmt.Sprint(params["mac"]))
		if mac == "" {
			return nil, fmt.Errorf("unblock_client requires valid mac")
		}
		params["mac"] = mac
		title = fmt.Sprintf("解封终端 %s", mac)
		summary = "移除该终端的 MAC 封禁规则"

	case "kick_client":
		ip := cleanStrParam(params["ip_addr"])
		if ip == "" {
			return nil, fmt.Errorf("kick_client requires ip_addr")
		}
		params["ip_addr"] = ip
		title = fmt.Sprintf("踢下线终端 %s", ip)
		summary = "强制断开该终端的在线认证会话"

	case "wake_wol":
		dev, _ := params["device"].(string)
		mac := normalizeMAC(fmt.Sprint(params["mac"]))
		params["mac"] = mac
		if dev == "" && mac == "" {
			return nil, fmt.Errorf("wake_wol requires device or mac")
		}
		target := dev
		if target == "" {
			target = mac
		}
		title = fmt.Sprintf("远程唤醒 %s", target)
		if mac != "" && dev != "" {
			summary = fmt.Sprintf("向 %s 发送 Wake-on-LAN 魔术包", mac)
		} else {
			summary = "发送 Wake-on-LAN 魔术包唤醒设备"
		}

	case "create_port_mapping":
		wanPort := cleanStrParam(params["wan_port"])
		lanAddr := cleanStrParam(params["lan_addr"])
		lanPort := cleanStrParam(params["lan_port"])
		proto := cleanStrParam(params["protocol"])
		if proto == "" {
			proto = "tcp+udp"
			params["protocol"] = proto
		}
		if wanPort == "" || lanAddr == "" || lanPort == "" {
			return nil, fmt.Errorf("create_port_mapping requires wan_port, lan_addr, lan_port")
		}
		title = fmt.Sprintf("新增端口映射 :%s → %s:%s", wanPort, lanAddr, lanPort)
		summary = fmt.Sprintf("协议 %s · 外部端口 %s 转发到内网 %s:%s", proto, wanPort, lanAddr, lanPort)

	case "reconnect_wan":
		ifaceID := int(anyNum(params["interface_id"]))
		if ifaceID <= 0 {
			ifaceID = 1
		}
		params["interface_id"] = ifaceID
		title = fmt.Sprintf("重拨 WAN 接口 #%d", ifaceID)
		summary = "触发 PPPoE / WAN 接口重新拨号，期间网络会短暂中断"

	default:
		return nil, fmt.Errorf("unsupported write tool: %s", toolName)
	}

	now := time.Now()
	act := &PendingAction{
		ID:        "act_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:14],
		SessionID: sessionID,
		RouterID:  routerName,
		ToolName:  toolName,
		Title:     title,
		Summary:   summary,
		Params:    params,
		Status:    "pending",
		CreatedAt: now,
		ExpiresAt: now.Add(pendingActionTTL),
	}
	savePendingAction(act)
	return act, nil
}

func cleanStrParam(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "<nil>" {
		return ""
	}
	return s
}

// executeConfirmedAction runs an approved write action against the target router.
func executeConfirmedAction(ctx context.Context, act *PendingAction) (string, error) {
	m := ikuai.GetRegistry().Get(act.RouterID)
	if m == nil {
		return "", fmt.Errorf("router %q not found", act.RouterID)
	}
	switch act.ToolName {
	case "block_client":
		mac := normalizeMAC(fmt.Sprint(act.Params["mac"]))
		mins := int(anyNum(act.Params["minutes"]))
		reason, _ := act.Params["reason"].(string)
		if modeRaw, err := m.RawCall(ctx, "GET", "/security/mac-mode", nil, nil, false); err == nil {
			if modeObj := unwrapMap(modeRaw); modeObj != nil {
				if v, ok := firstNumeric(modeObj, "mode"); ok && int(v) != 0 {
					return "", fmt.Errorf("当前处于 MAC 白名单模式，请先切换为黑名单模式")
				}
			}
		}
		tag := blockRuleTag(mac)
		_ = deleteMACRulesByTag(ctx, m, tag)
		createRaw, err := m.RawCall(ctx, "POST", "/security/mac-rules", nil, map[string]any{
			"enabled": "yes", "tagname": tag, "mac": mac, "comment": blockASCIIComment,
		}, false)
		if err != nil {
			return "", err
		}
		var ruleID int64
		if mp := unwrapMap(createRaw); mp != nil {
			if id, ok := firstNumeric(mp, "rowid", "id"); ok {
				ruleID = int64(id)
			}
		}
		var expiresAt *time.Time
		if mins > 0 {
			t := time.Now().Add(time.Duration(mins) * time.Minute)
			expiresAt = &t
		}
		if gdb := db.GetDB(); gdb != nil {
			now := time.Now()
			_ = gdb.WithContext(ctx).Model(&model.TimedClientBlock{}).
				Where("router_name = ? AND mac = ? AND status = ?", m.Name(), mac, "active").
				Updates(map[string]any{"status": "unblocked", "closed_at": &now}).Error
			_ = gdb.WithContext(ctx).Create(&model.TimedClientBlock{
				RouterName: m.Name(), MAC: mac, RuleTag: tag, RuleID: ruleID,
				Minutes: mins, ExpiresAt: expiresAt, Status: "active", Reason: strings.TrimSpace(reason),
			}).Error
		}
		return fmt.Sprintf("已封禁 %s（规则 #%d）", mac, ruleID), nil

	case "unblock_client":
		mac := normalizeMAC(fmt.Sprint(act.Params["mac"]))
		tag := blockRuleTag(mac)
		if err := deleteMACRulesByTag(ctx, m, tag); err != nil {
			return "", err
		}
		if gdb := db.GetDB(); gdb != nil {
			now := time.Now()
			_ = gdb.WithContext(ctx).Model(&model.TimedClientBlock{}).
				Where("router_name = ? AND mac = ? AND status = ?", m.Name(), mac, "active").
				Updates(map[string]any{"status": "unblocked", "closed_at": &now}).Error
		}
		return fmt.Sprintf("已解封 %s", mac), nil

	case "kick_client":
		body := map[string]any{
			"ip_addr": strings.TrimSpace(fmt.Sprint(act.Params["ip_addr"])),
		}
		if mac, _ := act.Params["mac"].(string); strings.TrimSpace(mac) != "" {
			body["mac"] = normalizeMAC(mac)
		}
		if _, err := m.RawCall(ctx, "POST", "/auth/online-users/kick", nil, body, false); err != nil {
			return "", err
		}
		return fmt.Sprintf("已踢下线 %v", body["ip_addr"]), nil

	case "wake_wol":
		dev, _ := act.Params["device"].(string)
		mac := normalizeMAC(fmt.Sprint(act.Params["mac"]))
		msg, err := ExecuteWOL(ctx, WOLRequest{
			DeviceName: dev, MAC: mac, RouterName: act.RouterID, Channel: "ai_assistant", Actor: "AIAssistant",
		})
		if err != nil {
			return "", err
		}
		return msg, nil

	case "create_port_mapping":
		wanPort := strings.TrimSpace(fmt.Sprint(act.Params["wan_port"]))
		lanAddr := strings.TrimSpace(fmt.Sprint(act.Params["lan_addr"]))
		lanPort := strings.TrimSpace(fmt.Sprint(act.Params["lan_port"]))
		proto, _ := act.Params["protocol"].(string)
		if proto == "" {
			proto = "tcp+udp"
		}
		comment, _ := act.Params["comment"].(string)
		if comment == "" {
			comment = "AI Assistant"
		}
		body := map[string]any{
			"enabled":   "yes",
			"comment":   comment,
			"interface": "all",
			"protocol":  proto,
			"wan_port":  wanPort,
			"lan_addr":  lanAddr,
			"lan_port":  lanPort,
		}
		raw, err := m.RawCall(ctx, "POST", "/network/dnat/rules", nil, body, false)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("已创建端口映射 :%s → %s:%s (%s)", wanPort, lanAddr, lanPort, string(raw)), nil

	case "reconnect_wan":
		ifaceID := int(anyNum(act.Params["interface_id"]))
		if ifaceID <= 0 {
			ifaceID = 1
		}
		if _, err := m.RawCall(ctx, "POST", "/wan:link_pppoe_reconnect", nil, map[string]any{"id": ifaceID}, false); err != nil {
			return "", err
		}
		return fmt.Sprintf("已触发 WAN #%d 重拨", ifaceID), nil

	default:
		return "", fmt.Errorf("unsupported action: %s", act.ToolName)
	}
}

func ListAgentActions(_ context.Context, c *app.RequestContext) {
	sid := strings.TrimSpace(string(c.Query("session_id")))
	rid := strings.TrimSpace(string(c.Query("router_id")))
	resp.Success(c, listPendingActions(sid, rid))
}

func ConfirmAgentAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "action id is required")
		return
	}
	var req struct {
		Approve *bool `json:"approve"`
	}
	_ = c.BindAndValidate(&req)
	approve := true
	if req.Approve != nil {
		approve = *req.Approve
	}

	// Atomic state transition to prevent double confirmation.
	pendingActionsMu.Lock()
	act, ok := pendingActions[id]
	if !ok {
		pendingActionsMu.Unlock()
		resp.NotFound(c, "action not found")
		return
	}
	if act.Status != "pending" {
		cp := *act
		pendingActionsMu.Unlock()
		resp.BadRequest(c, fmt.Sprintf("action already %s", cp.Status))
		return
	}
	now := time.Now()
	if now.After(act.ExpiresAt) {
		act.Status = "expired"
		pendingActionsMu.Unlock()
		resp.BadRequest(c, "action expired")
		return
	}
	if !approve {
		act.Status = "rejected"
		act.DecidedAt = &now
		cp := *act
		pendingActionsMu.Unlock()
		writeAIActionAudit(ctx, &cp, "rejected")
		resp.Success(c, cp)
		return
	}
	act.Status = "executing"
	cp := *act
	pendingActionsMu.Unlock()

	execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result, err := executeConfirmedAction(execCtx, &cp)
	doneAt := time.Now()

	pendingActionsMu.Lock()
	act.DecidedAt = &doneAt
	if err != nil {
		act.Status = "failed"
		act.Error = err.Error()
	} else {
		act.Status = "executed"
		act.Result = result
	}
	final := *act
	pendingActionsMu.Unlock()

	if err != nil {
		writeAIActionAudit(ctx, &final, "failed")
		resp.ErrorWithMessage(c, 1008, err.Error())
		return
	}
	writeAIActionAudit(ctx, &final, "executed")
	resp.Success(c, final)
}

func writeAIActionAudit(ctx context.Context, act *PendingAction, actionStatus string) {
	gdb := db.GetDB()
	if gdb == nil {
		return
	}
	status := 200
	if actionStatus == "rejected" {
		status = 204
	} else if actionStatus == "failed" {
		status = 500
	}
	_ = gdb.WithContext(ctx).Create(&model.AuditLog{
		Actor:    "AIAssistant",
		Method:   "POST",
		Path:     "/api/v1/agent/actions/" + act.ID + "/confirm?tool=" + act.ToolName + "&status=" + actionStatus,
		RouterID: act.RouterID,
		Status:   status,
		IP:       "internal",
	}).Error
}
