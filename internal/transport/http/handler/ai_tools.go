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
	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/guardx/toolfail"
	"github.com/oekit/logx"
	"github.com/yi-nology/goagent-kernel/commitgate"
	"github.com/yi-nology/goagent-kernel/sideeffect"
	"github.com/zy84338719/ikuai-tools-service/internal/agentcore"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/gorm"
)

type PendingAction struct {
	ID             string         `json:"id"`
	SessionID      string         `json:"session_id"`
	RouterID       string         `json:"router_id"`
	Resource       string         `json:"resource"`
	ToolName       string         `json:"tool_name"`
	Title          string         `json:"title"`
	Summary        string         `json:"summary"`
	Params         map[string]any `json:"params"`
	PayloadDigest  string         `json:"payload_digest,omitempty"`
	IdempotencyKey string         `json:"idempotency_key"`
	RetrySafety    string         `json:"retry_safety"`
	Status         string         `json:"status"` // pending | executing | executed | rejected | failed | uncertain | expired
	Result         string         `json:"result,omitempty"`
	Error          string         `json:"error,omitempty"`
	FailureClass   string         `json:"failure_class,omitempty"`
	Retryable      bool           `json:"retryable"`
	CreatedAt      time.Time      `json:"created_at"`
	ExpiresAt      time.Time      `json:"expires_at"`
	DecidedAt      *time.Time     `json:"decided_at,omitempty"`
}

var (
	agentCoreOnce sync.Once
	agentEngine   *agentcore.AgentEngine
	agentToolCh   *agentcore.ToolChain
	agentEffStore *agentcore.EffectStore
	agentRunner   *sideeffect.Runner
	agentGate     *commitgate.Guard
)

// InitAgentEngine boots the goagent-runtime backed AgentEngine with durable SQLite WAL
// storage (runtime sessions/checkpoints + SOP workflow DAGs + control plane) and registers
// the real router tool executor.
func InitAgentEngine(dataDir string) error {
	var initErr error
	agentCoreOnce.Do(func() {
		var rtDB, wfDB, ctrlFile string
		if strings.TrimSpace(dataDir) != "" && dataDir != ":memory:" {
			rtDB = dataDir + "/agent-runtime.db"
			wfDB = dataDir + "/agent-workflow.db"
			ctrlFile = dataDir + "/agent-control.json"
		}
		eng, err := agentcore.NewAgentEngine(agentcore.EngineOptions{
			RuntimeSQLitePath:  rtDB,
			WorkflowSQLitePath: wfDB,
			ControlFilePath:    ctrlFile,
			ToolExecutor:       executeRawRouterTool,
		})
		if err != nil {
			initErr = err
			logx.Error("init AgentEngine failed", logx.ErrKey, err)
			return
		}
		agentEngine = eng
		agentToolCh = eng.ToolChain()
		agentEffStore = agentcore.NewEffectStore(db.GetDB())
		agentRunner = agentcore.NewRunner(agentEffStore, 20*time.Second)
		agentGate = agentcore.NewCommitGuard()
	})
	return initErr
}

func initAgentCore() {
	_ = InitAgentEngine("")
}

func getAgentEngine() *agentcore.AgentEngine {
	initAgentCore()
	return agentEngine
}

// CloseAgentEngine flushes and releases goagent-runtime SQLite/workflow handles on shutdown.
func CloseAgentEngine() error {
	if agentEngine != nil {
		return agentEngine.Close()
	}
	return nil
}

func getAgentToolChain() *agentcore.ToolChain {
	initAgentCore()
	return agentToolCh
}

func getAgentRunner() *sideeffect.Runner {
	initAgentCore()
	return agentRunner
}

func getAgentCommitGate() *commitgate.Guard {
	initAgentCore()
	return agentGate
}

func pendingActionFromRow(r *model.AIPendingAction) PendingAction {
	params := map[string]any{}
	if strings.TrimSpace(r.ParamsJSON) != "" {
		_ = json.Unmarshal([]byte(r.ParamsJSON), &params)
	}
	status := r.Status
	if status == "pending" && time.Now().After(r.ExpiresAt) {
		status = "expired"
	}
	return PendingAction{
		ID:             r.ID,
		SessionID:      r.SessionID,
		RouterID:       r.RouterID,
		Resource:       r.Resource,
		ToolName:       r.ToolName,
		Title:          r.Title,
		Summary:        r.Summary,
		Params:         params,
		PayloadDigest:  r.PayloadDigest,
		IdempotencyKey: r.IdempotencyKey,
		RetrySafety:    r.RetrySafety,
		Status:         status,
		Result:         r.Result,
		Error:          r.Error,
		FailureClass:   r.FailureClass,
		Retryable:      r.Retryable,
		CreatedAt:      r.CreatedAt,
		ExpiresAt:      r.ExpiresAt,
		DecidedAt:      r.DecidedAt,
	}
}

// isWriteAITool reports whether the named tool is classified as a mutating write tool
// by the single-source ToolChain registry.
func isWriteAITool(name string) bool {
	spec, ok := getAgentToolChain().Spec(name)
	return ok && spec.RiskLevel == "write"
}

// executeRawRouterTool executes a tool against the router or DB when already approved
// by the non-bypassable ToolChain (read tools or human-confirmed write actions).
func executeRawRouterTool(ctx context.Context, routerName, toolName, argsJSON string) (string, error) {
	switch toolName {
	case "get_overview":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		b, err := buildOverviewPayload(ctx, m)
		if err != nil {
			return "", err
		}
		return string(b), nil

	case "list_online_clients":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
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
		return string(raw), nil

	case "list_port_mappings":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		raw, err := m.RawCall(ctx, "GET", "/network/dnat/rules", map[string]string{"limit": "100"}, nil, false)
		if err != nil {
			return "", err
		}
		return string(raw), nil

	case "list_docker_containers":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		raw, err := m.SessionActionCall(ctx, "docker_container", "show", map[string]any{"TYPE": "data"}, false)
		if err != nil {
			return "", err
		}
		return string(raw), nil

	case "list_virtual_machines":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		raw, err := m.SessionActionCall(ctx, "qemu", "show", map[string]any{"TYPE": "total,data"}, false)
		if err != nil {
			return "", err
		}
		return string(raw), nil

	case "list_disk_partitions":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		res, err := m.Disk().List(ctx)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(res)
		return string(b), nil

	case "list_api_tokens":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		res, err := m.Admin().ListAPITokens(ctx)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(res)
		return string(b), nil

	case "list_files":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		path := "/"
		var fArgs struct {
			Path string `json:"path"`
		}
		if json.Unmarshal([]byte(argsJSON), &fArgs) == nil && strings.TrimSpace(fArgs.Path) != "" {
			path = strings.TrimSpace(fArgs.Path)
		}
		res, err := m.Storage().ListFiles(ctx, path)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(res)
		return string(b), nil

	case "list_packet_captures":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		res, err := m.Tools().ListCaptures(ctx)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(res)
		return string(b), nil

	case "list_arp_bindings":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		kw := ""
		var aArgs struct {
			Keyword string `json:"keyword"`
		}
		if json.Unmarshal([]byte(argsJSON), &aArgs) == nil {
			kw = strings.TrimSpace(aArgs.Keyword)
		}
		res, err := m.NetOps().ListARP(ctx, kw)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(res)
		return string(b), nil

	case "list_wol_devices":
		gdb := db.GetDB()
		var devices []model.WOLDevice
		if gdb != nil {
			_ = gdb.WithContext(ctx).Find(&devices).Error
		}
		b, _ := json.Marshal(devices)
		return string(b), nil

	case "get_health_score":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		hpRaw, _ := m.RawCall(ctx, "GET", "/homepage", map[string]string{"TYPE": "comprehensive_health"}, nil, false)
		chkRaw, _ := m.RawCall(ctx, "GET", "/iksyscheck", map[string]string{"TYPE": "data"}, nil, false)
		b, _ := json.Marshal(map[string]any{
			"homepage_health": parseJSONAny(string(hpRaw)),
			"check_detail":    parseJSONAny(string(chkRaw)),
		})
		return string(b), nil

	default:
		if act, err := loadActionByID(ctx, routerName, toolName); err == nil {
			return executeConfirmedAction(ctx, act)
		}
		return "", toolfail.New(toolfail.ClassInvalidArgument, "unknown_tool", fmt.Sprintf("unsupported raw tool: %s", toolName))
	}
}

func loadActionByID(ctx context.Context, routerID, toolName string) (*PendingAction, error) {
	gdb := db.GetDB()
	if gdb == nil {
		return nil, gorm.ErrRecordNotFound
	}
	var row model.AIPendingAction
	if err := gdb.WithContext(ctx).Where("router_id = ? AND tool_name = ?", routerID, toolName).Order("created_at DESC").First(&row).Error; err != nil {
		return nil, err
	}
	pa := pendingActionFromRow(&row)
	return &pa, nil
}

// proposeWriteTool validates parameters and persists a durable AIPendingAction
// to SQLite with a deterministic scoped idempotency key and explicit RetrySafety.
func proposeWriteTool(ctx context.Context, sessionID, routerName, toolName, argsJSON string) (*PendingAction, error) {
	params := map[string]any{}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &params); err != nil {
			return nil, fmt.Errorf("invalid tool arguments: %w", err)
		}
	}

	var title, summary string
	switch toolName {
	case "block_client":
		mac := normalizeMAC(agentcore.CleanStr(params["mac"]))
		if mac == "" {
			return nil, fmt.Errorf("block_client requires valid mac")
		}
		params["mac"] = mac
		mins := int(anyNum(params["minutes"]))
		params["minutes"] = mins
		reason := agentcore.CleanStr(params["reason"])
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
		mac := normalizeMAC(agentcore.CleanStr(params["mac"]))
		if mac == "" {
			return nil, fmt.Errorf("unblock_client requires valid mac")
		}
		params["mac"] = mac
		title = fmt.Sprintf("解封终端 %s", mac)
		summary = "移除该终端的 MAC 封禁规则（幂等操作）"

	case "kick_client":
		ip := agentcore.CleanStr(params["ip_addr"])
		if ip == "" {
			return nil, fmt.Errorf("kick_client requires ip_addr")
		}
		params["ip_addr"] = ip
		title = fmt.Sprintf("踢下线终端 %s", ip)
		summary = "强制断开该终端的在线认证会话"

	case "wake_wol":
		dev := agentcore.CleanStr(params["device"])
		mac := normalizeMAC(agentcore.CleanStr(params["mac"]))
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
			summary = "发送 Wake-on-LAN 魔术包唤醒设备（幂等操作）"
		}

	case "create_port_mapping":
		wanPort := agentcore.CleanStr(params["wan_port"])
		lanAddr := agentcore.CleanStr(params["lan_addr"])
		lanPort := agentcore.CleanStr(params["lan_port"])
		proto := agentcore.CleanStr(params["protocol"])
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

	spec := agentcore.DefaultToolSpecs()[toolName]
	safetyStr := "unsafe"
	if spec.RetrySafety == sideeffect.RetrySafetySafe {
		safetyStr = "safe"
	}
	paramsBytes, _ := json.Marshal(params)
	paramsStr := string(paramsBytes)
	if routerName == "" {
		routerName = "default"
	}

	now := time.Now()
	actID := "act_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:14]
	idemKey := string(sideeffect.NewActionKeyBuilderFor(routerName, "ikuai-agent").Key(actID))
	row := &model.AIPendingAction{
		ID:             actID,
		SessionID:      sessionID,
		RouterID:       routerName,
		Resource:       routerName + "/" + spec.ResourceTag,
		ToolName:       toolName,
		Title:          title,
		Summary:        summary,
		ParamsJSON:     paramsStr,
		PayloadDigest:  sideeffect.HashPayload(paramsBytes),
		IdempotencyKey: idemKey,
		RetrySafety:    safetyStr,
		Status:         "pending",
		CreatedAt:      now,
		ExpiresAt:      now.Add(15 * time.Minute),
	}

	if gdb := db.GetDB(); gdb != nil {
		if err := gdb.WithContext(ctx).Create(row).Error; err != nil {
			return nil, fmt.Errorf("persist pending action: %w", err)
		}
	}
	pa := pendingActionFromRow(row)
	return &pa, nil
}

// executeConfirmedAction runs an approved write action against the target router.
func executeConfirmedAction(ctx context.Context, act *PendingAction) (string, error) {
	m := ikuai.GetRegistry().Get(act.RouterID)
	if m == nil {
		return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", act.RouterID))
	}
	switch act.ToolName {
	case "block_client":
		mac := normalizeMAC(agentcore.CleanStr(act.Params["mac"]))
		mins := int(anyNum(act.Params["minutes"]))
		reason := agentcore.CleanStr(act.Params["reason"])
		if modeRaw, err := m.RawCall(ctx, "GET", "/security/mac-mode", nil, nil, false); err == nil {
			if modeObj := unwrapMap(modeRaw); modeObj != nil {
				if v, ok := firstNumeric(modeObj, "mode"); ok && int(v) != 0 {
					return "", toolfail.New(toolfail.ClassInvalidArgument, "mac_whitelist_mode", "当前处于 MAC 白名单模式，请先切换为黑名单模式")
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
		mac := normalizeMAC(agentcore.CleanStr(act.Params["mac"]))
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
			"ip_addr": agentcore.CleanStr(act.Params["ip_addr"]),
		}
		if mac := agentcore.CleanStr(act.Params["mac"]); mac != "" {
			body["mac"] = normalizeMAC(mac)
		}
		if _, err := m.RawCall(ctx, "POST", "/auth/online-users/kick", nil, body, false); err != nil {
			return "", err
		}
		return fmt.Sprintf("已踢下线 %v", body["ip_addr"]), nil

	case "wake_wol":
		dev := agentcore.CleanStr(act.Params["device"])
		mac := normalizeMAC(agentcore.CleanStr(act.Params["mac"]))
		msg, err := ExecuteWOL(ctx, WOLRequest{
			DeviceName: dev, MAC: mac, RouterName: act.RouterID, Channel: "ai_assistant", Actor: "AIAssistant",
		})
		if err != nil {
			return "", err
		}
		return msg, nil

	case "create_port_mapping":
		wanPort := agentcore.CleanStr(act.Params["wan_port"])
		lanAddr := agentcore.CleanStr(act.Params["lan_addr"])
		lanPort := agentcore.CleanStr(act.Params["lan_port"])
		proto := agentcore.CleanStr(act.Params["protocol"])
		if proto == "" {
			proto = "tcp+udp"
		}
		comment := agentcore.CleanStr(act.Params["comment"])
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
		return fmt.Sprintf("已创建端口映射 :%s → %s:%s (%s)", wanPort, lanAddr, lanPort, logredact.Redact(string(raw))), nil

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
		return "", toolfail.New(toolfail.ClassInvalidArgument, "unsupported_action", "unsupported action: "+act.ToolName)
	}
}

func ListAgentActions(ctx context.Context, c *app.RequestContext) {
	sid := strings.TrimSpace(string(c.Query("session_id")))
	rid := strings.TrimSpace(string(c.Query("router_id")))
	gdb := db.GetDB()
	if gdb == nil {
		resp.Success(c, []PendingAction{})
		return
	}
	q := gdb.WithContext(ctx).Order("created_at DESC").Limit(100)
	if sid != "" {
		q = q.Where("session_id = ?", sid)
	}
	if rid != "" {
		q = q.Where("router_id = ?", rid)
	}
	var rows []model.AIPendingAction
	if err := q.Find(&rows).Error; err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	out := make([]PendingAction, 0, len(rows))
	for i := range rows {
		out = append(out, pendingActionFromRow(&rows[i]))
	}
	resp.Success(c, out)
}

// ConfirmAgentAction executes or rejects a persisted AIPendingAction through the
// goagent-kernel/sideeffect Runner (single-winner DB lease + idempotent replay)
// and commitgate.Guard (terminal-state exclusivity).
func ConfirmAgentAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "action id is required")
		return
	}
	gdb := db.GetDB()
	if gdb == nil {
		resp.InternalError(c, "database not initialized")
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

	var row model.AIPendingAction
	if err := gdb.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		resp.NotFound(c, "action not found")
		return
	}
	if row.Status != "pending" {
		resp.BadRequest(c, fmt.Sprintf("action already %s", row.Status))
		return
	}
	now := time.Now()
	if now.After(row.ExpiresAt) {
		_ = gdb.WithContext(ctx).Model(&row).Updates(map[string]any{"status": "expired", "decided_at": &now}).Error
		resp.BadRequest(c, "action expired")
		return
	}

	if !approve {
		// Atomic CAS transition pending -> rejected.
		res := gdb.WithContext(ctx).Model(&model.AIPendingAction{}).
			Where("id = ? AND status = 'pending'", id).
			Updates(map[string]any{"status": "rejected", "decided_at": &now})
		if res.Error != nil || res.RowsAffected == 0 {
			resp.BadRequest(c, "action already decided")
			return
		}
		_ = gdb.WithContext(ctx).Where("id = ?", id).First(&row).Error
		writeAIActionAudit(ctx, &row, "rejected")
		resp.Success(c, pendingActionFromRow(&row))
		return
	}

	// Single-winner terminal commit gate + sideeffect.Runner idempotency + lease fencing.
	gate := getAgentCommitGate()
	ref := commitgate.Ref{RunID: row.SessionID, Step: row.ID}
	commitLease, gateErr := gate.Acquire(ctx, commitgate.Commit{
		Ref: ref, Status: "executing", Branch: "human_confirm",
	})
	if gateErr != nil {
		resp.BadRequest(c, gateErr.Error())
		return
	}
	defer gate.ReleaseLease(ctx, commitLease)

	pa := pendingActionFromRow(&row)
	act := agentcore.ActionForPending(&row)
	runner := getAgentRunner()

	execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	eff := sideeffect.Effect{
		Prepare: func(_ context.Context) (any, error) {
			return pa, nil
		},
		Apply: func(applyCtx context.Context, prepared any, _ sideeffect.Lease) (sideeffect.Result, error) {
			target := prepared.(*PendingAction)
			applyCtx = agentcore.WithExecMeta(applyCtx, &agentcore.ExecutionContext{
				CallID:           target.ID,
				SessionID:        target.SessionID,
				RouterID:         target.RouterID,
				Caller:           "human_confirm",
				AllowWriteDirect: true,
			})
			out, err := executeConfirmedAction(applyCtx, target)
			if err != nil {
				return sideeffect.Result{}, err
			}
			return sideeffect.Result{Payload: []byte(out)}, nil
		},
	}

	seRes, _, err := runner.ExecuteWith(execCtx, act, eff)
	doneAt := time.Now()

	if err != nil {
		cls := toolfail.Classify(err)
		errMsg := logredact.Redact(err.Error())
		status := "failed"
		if cls == toolfail.ClassUnknown && row.RetrySafety == "unsafe" {
			status = "uncertain"
		}
		_ = gdb.WithContext(ctx).Model(&model.AIPendingAction{}).Where("id = ?", id).Updates(map[string]any{
			"status":        status,
			"error":         errMsg,
			"failure_class": string(cls),
			"retryable":     toolfail.Retryable(err),
			"decided_at":    &doneAt,
		}).Error
		_ = gdb.WithContext(ctx).Where("id = ?", id).First(&row).Error
		writeAIActionAudit(ctx, &row, status)
		resp.ErrorWithMessage(c, 1008, errMsg)
		return
	}

	if seRes == sideeffect.OutcomeContended {
		resp.BadRequest(c, "action is already executing")
		return
	}
	if seRes == sideeffect.OutcomeUncertain {
		resp.BadRequest(c, "action outcome is uncertain and requires reconciliation")
		return
	}

	_ = gdb.WithContext(ctx).Where("id = ?", id).First(&row).Error
	writeAIActionAudit(ctx, &row, "executed")
	resp.Success(c, pendingActionFromRow(&row))
}

func writeAIActionAudit(ctx context.Context, act *model.AIPendingAction, actionStatus string) {
	gdb := db.GetDB()
	if gdb == nil {
		return
	}
	status := 200
	if actionStatus == "rejected" {
		status = 204
	} else if actionStatus == "failed" || actionStatus == "uncertain" {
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

// ListAgentInvocations returns the durable Tool Invocation Journal (AIInvocationLog).
func ListAgentInvocations(ctx context.Context, c *app.RequestContext) {
	sid := strings.TrimSpace(string(c.Query("session_id")))
	rid := strings.TrimSpace(string(c.Query("router_id")))
	limit := 60
	if raw := string(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	gdb := db.GetDB()
	if gdb == nil {
		resp.Success(c, []model.AIInvocationLog{})
		return
	}
	q := gdb.WithContext(ctx).Order("id DESC").Limit(limit)
	if sid != "" {
		q = q.Where("session_id = ?", sid)
	}
	if rid != "" {
		q = q.Where("router_id = ?", rid)
	}
	var logs []model.AIInvocationLog
	if err := q.Find(&logs).Error; err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, logs)
}

// ListAgentWorkflows returns the deterministic SOP workflow catalog + recent execution history.
func ListAgentWorkflows(ctx context.Context, c *app.RequestContext) {
	rid := strings.TrimSpace(string(c.Query("router_id")))
	var runs []model.AIWorkflowRun
	if gdb := db.GetDB(); gdb != nil {
		q := gdb.WithContext(ctx).Order("id DESC").Limit(20)
		if rid != "" {
			q = q.Where("router_id = ?", rid)
		}
		_ = q.Find(&runs).Error
	}
	type wfSummary struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		Description string `json:"description"`
		NeedsTarget bool   `json:"needs_target"`
		TargetHint  string `json:"target_hint,omitempty"`
		StepCount   int    `json:"step_count"`
	}
	defs := agentcore.AllWorkflows()
	catalog := make([]wfSummary, 0, len(defs))
	for _, d := range defs {
		catalog = append(catalog, wfSummary{
			ID: d.ID, Title: d.Title, Description: d.Description,
			NeedsTarget: d.NeedsTarget, TargetHint: d.TargetHint, StepCount: len(d.Steps),
		})
	}
	resp.Success(c, map[string]any{
		"workflows": catalog,
		"runs":      runs,
	})
}

// GetAgentTrace returns the hierarchical goagent-runtime/trace projection
// (Session → Run → Turn → ToolCall / Step → Attempt + 9-question Answer + Token Usage).
func GetAgentTrace(ctx context.Context, c *app.RequestContext) {
	sid := strings.TrimSpace(string(c.Query("session_id")))
	if sid == "" {
		resp.BadRequest(c, "session_id is required")
		return
	}
	runID := strings.TrimSpace(string(c.Query("run_id")))
	eng := getAgentEngine()
	if eng == nil {
		resp.InternalError(c, "agent engine not initialized")
		return
	}
	resp.Success(c, eng.TraceSnapshot(sid, runID))
}

// SteerAgentSession enqueues a runtime steering instruction for an active chat session
// via goagent-runtime/control.
func SteerAgentSession(ctx context.Context, c *app.RequestContext) {
	sid := strings.TrimSpace(string(c.Param("id")))
	var req struct {
		Content   string `json:"content"`
		CommandID string `json:"command_id"`
	}
	if err := c.BindAndValidate(&req); err != nil || sid == "" || strings.TrimSpace(req.Content) == "" {
		resp.BadRequest(c, "session id and content are required")
		return
	}
	eng := getAgentEngine()
	if eng == nil {
		resp.InternalError(c, "agent engine not initialized")
		return
	}
	cmdID := strings.TrimSpace(req.CommandID)
	if cmdID == "" {
		cmdID = "steer_" + uuid.NewString()[:12]
	}
	if err := eng.Steer(ctx, sid, cmdID, strings.TrimSpace(req.Content)); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	resp.Success(c, map[string]any{
		"session_id": sid,
		"command_id": cmdID,
		"status":     "queued",
	})
}
