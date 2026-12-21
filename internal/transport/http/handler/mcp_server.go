package handler

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/oagentkit/guardx/invoke"
	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/guardx/toolfail"
	"github.com/oagentkit/toolgate/policy"
	"github.com/oekit/logx"
	"github.com/yi-nology/goagent-kernel/sideeffect"
	"github.com/zy84338719/ikuai-tools-service/internal/agentcore"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

const (
	mcpServerName       = "ikuai-mcp"
	mcpServerTitle      = "iKuai Router MCP Server"
	mcpEndpointPath     = "/api/v1/mcp"
	mcpDefaultVersion   = "2.0.0"
	mcpInstructionsText = "iKuai v4 路由器管理平台 MCP 服务。\n" +
		"1. 多路由器：先调用 list_routers 获取已纳管的 router_id；路由器级工具均支持可选参数 router_id，不传时默认操作当前默认路由器。\n" +
		"2. 只读查询（自动执行）：包含 list_routers、get_overview、list_online_clients、list_network_interfaces、list_port_mappings、list_docker_containers、list_virtual_machines、list_disk_partitions、list_api_tokens、list_files、list_packet_captures、list_arp_bindings、list_wol_devices、get_health_score、list_pending_actions、list_timed_blocks、list_audit_logs、list_agent_invocations。\n" +
		"3. 变更操作（人工审批制）：block_client、unblock_client、kick_client、wake_wol、create_port_mapping、reconnect_wan 不会直接修改路由器；调用后会创建待审批动作并返回 action_id，需管理员在 iKuai 管理后台确认执行，随后可通过 list_pending_actions 查询审批结果。"
)

type mcpToolEntry struct {
	Spec           agentcore.ToolSpecMeta
	Title          string
	Scope          string // "platform" | "router"
	IdempotentHint bool
	RawSchema      json.RawMessage
}

var (
	mcpOnce          sync.Once
	mcpEntries       []mcpToolEntry
	mcpEntryMap      map[string]mcpToolEntry
	mcpToolChainInst *agentcore.ToolChain
	mcpServerInst    *mcpserver.MCPServer
	mcpHTTPInst      *mcpserver.StreamableHTTPServer
)

func currentServerVersion() string {
	if conf.GlobalConfig != nil && strings.TrimSpace(conf.GlobalConfig.App.Version) != "" {
		return strings.TrimSpace(conf.GlobalConfig.App.Version)
	}
	return mcpDefaultVersion
}

func mcpEntryOrder() []string {
	return []string{
		// Platform / fleet read-only tools
		"list_routers",
		"list_pending_actions",
		"list_timed_blocks",
		"list_audit_logs",
		"list_agent_invocations",
		// Router-scoped read-only tools
		"get_overview",
		"list_online_clients",
		"list_network_interfaces",
		"list_port_mappings",
		"list_docker_containers",
		"list_virtual_machines",
		"list_disk_partitions",
		"list_api_tokens",
		"list_files",
		"list_packet_captures",
		"list_arp_bindings",
		"list_wol_devices",
		"get_health_score",
		// Router-scoped write-proposal tools (human confirmation required)
		"block_client",
		"unblock_client",
		"kick_client",
		"wake_wol",
		"create_port_mapping",
		"reconnect_wan",
	}
}

func buildMCPToolEntries() ([]mcpToolEntry, map[string]mcpToolEntry) {
	coreSpecs := agentcore.DefaultToolSpecs()

	listLimitValidator := func(args map[string]any) error {
		if v, ok := args["limit"]; ok && v != nil && agentcore.CleanStr(v) != "" {
			n, err := strconv.Atoi(agentcore.CleanStr(v))
			if err != nil || n <= 0 || n > 200 {
				return toolfail.New(toolfail.ClassInvalidArgument, "invalid_limit", "limit must be an integer between 1 and 200")
			}
		}
		return nil
	}

	listPendingValidator := func(args map[string]any) error {
		if err := listLimitValidator(args); err != nil {
			return err
		}
		if st := strings.ToLower(agentcore.CleanStr(args["status"])); st != "" {
			switch st {
			case "pending", "executing", "executed", "rejected", "failed", "uncertain", "expired":
			default:
				return toolfail.New(toolfail.ClassInvalidArgument, "invalid_status", "status must be one of pending|executing|executed|rejected|failed|uncertain|expired")
			}
		}
		return nil
	}

	extraSpecs := map[string]agentcore.ToolSpecMeta{
		"list_routers": {
			Name:        "list_routers",
			Description: "列出平台纳管的全部爱快路由器（名称、备注、接入方式 direct/agent、在线状态、延迟、默认路由器标记）",
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			RiskLevel:   "read",
			ResourceTag: "routers",
			RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_pending_actions": {
			Name:        "list_pending_actions",
			Description: "查询 AI/MCP 提交的待审批与历史写操作动作（用于管理员核对或 AI 查询自己提交动作的审批执行状态）",
			Parameters: json.RawMessage(`{"type":"object","properties":{` +
				`"router_id":{"type":"string","description":"可选，按路由器筛选"},` +
				`"status":{"type":"string","description":"可选状态过滤：pending | executing | executed | rejected | failed | uncertain | expired"},` +
				`"limit":{"type":"integer","description":"返回条数，默认 30，最大 200"}` +
				`}}`),
			RiskLevel:   "read",
			ResourceTag: "actions",
			RetrySafety: sideeffect.RetrySafetySafe,
			Validate:    listPendingValidator,
		},
		"list_timed_blocks": {
			Name:        "list_timed_blocks",
			Description: "查询终端临时封禁台账（含路由器、MAC、状态、封禁时长、原因与到期时间）",
			Parameters: json.RawMessage(`{"type":"object","properties":{` +
				`"router_id":{"type":"string","description":"可选，按路由器筛选"},` +
				`"status":{"type":"string","description":"可选状态过滤：active | unblocked | expired"},` +
				`"limit":{"type":"integer","description":"返回条数，默认 50，最大 200"}` +
				`}}`),
			RiskLevel:   "read",
			ResourceTag: "mac-filter",
			RetrySafety: sideeffect.RetrySafetySafe,
			Validate:    listLimitValidator,
		},
		"list_audit_logs": {
			Name:        "list_audit_logs",
			Description: "查询平台近期变更与操作审计日志（含 HTTP/MCP 写操作与动作确认记录）",
			Parameters: json.RawMessage(`{"type":"object","properties":{` +
				`"router_id":{"type":"string","description":"可选，按路由器筛选"},` +
				`"limit":{"type":"integer","description":"返回条数，默认 30，最大 200"}` +
				`}}`),
			RiskLevel:   "read",
			ResourceTag: "audit",
			RetrySafety: sideeffect.RetrySafetySafe,
			Validate:    listLimitValidator,
		},
		"list_agent_invocations": {
			Name:        "list_agent_invocations",
			Description: "查询近期 AI/MCP 工具调用审计轨迹（调用来源、风险等级、状态、耗时与摘要）",
			Parameters: json.RawMessage(`{"type":"object","properties":{` +
				`"router_id":{"type":"string","description":"可选，按路由器筛选"},` +
				`"tool_name":{"type":"string","description":"可选，按工具名筛选"},` +
				`"limit":{"type":"integer","description":"返回条数，默认 30，最大 200"}` +
				`}}`),
			RiskLevel:   "read",
			ResourceTag: "invocations",
			RetrySafety: sideeffect.RetrySafetySafe,
			Validate:    listLimitValidator,
		},
		"list_network_interfaces": {
			Name:        "list_network_interfaces",
			Description: "查询路由器 WAN 与 LAN 接口配置、IP/网关与链路状态",
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			RiskLevel:   "read",
			ResourceTag: "interfaces",
			RetrySafety: sideeffect.RetrySafetySafe,
		},
	}

	titles := map[string]string{
		"list_routers":            "列出路由器",
		"list_pending_actions":    "查询待审批动作",
		"list_timed_blocks":       "查询临时封禁台账",
		"list_audit_logs":         "查询平台审计日志",
		"list_agent_invocations":  "查询工具调用记录",
		"get_overview":            "获取路由器总览",
		"list_online_clients":     "查询在线终端",
		"list_network_interfaces": "查询 WAN/LAN 接口",
		"list_port_mappings":      "查询端口映射",
		"list_docker_containers":  "查询 Docker 容器",
		"list_virtual_machines":   "查询虚拟机列表",
		"list_disk_partitions":    "查询磁盘与分区",
		"list_api_tokens":         "查询 API 令牌",
		"list_files":              "浏览路由器文件",
		"list_packet_captures":    "查询抓包任务",
		"list_arp_bindings":       "查询 ARP 绑定表",
		"list_wol_devices":        "查询 WOL 设备",
		"get_health_score":        "获取健康评分",
		"block_client":            "提议封禁终端",
		"unblock_client":          "提议解封终端",
		"kick_client":             "提议踢下线终端",
		"wake_wol":                "提议远程唤醒",
		"create_port_mapping":     "提议新增端口映射",
		"reconnect_wan":           "提议重拨 WAN",
	}

	platformTools := map[string]bool{
		"list_routers":           true,
		"list_pending_actions":   true,
		"list_timed_blocks":      true,
		"list_audit_logs":        true,
		"list_agent_invocations": true,
	}

	merged := make(map[string]agentcore.ToolSpecMeta, len(coreSpecs)+len(extraSpecs))
	for k, v := range coreSpecs {
		merged[k] = v
	}
	for k, v := range extraSpecs {
		merged[k] = v
	}

	order := mcpEntryOrder()
	entries := make([]mcpToolEntry, 0, len(order))
	entryMap := make(map[string]mcpToolEntry, len(order))
	for _, name := range order {
		spec, ok := merged[name]
		if !ok {
			continue
		}
		scope := "router"
		rawSchema := augmentSchemaWithRouterID(spec.Parameters)
		if platformTools[name] {
			scope = "platform"
			rawSchema = spec.Parameters
		}
		isIdem := spec.RiskLevel == "read" || spec.RetrySafety == sideeffect.RetrySafetySafe
		entry := mcpToolEntry{
			Spec:           spec,
			Title:          titles[name],
			Scope:          scope,
			IdempotentHint: isIdem,
			RawSchema:      rawSchema,
		}
		entries = append(entries, entry)
		entryMap[name] = entry
	}
	return entries, entryMap
}

func augmentSchemaWithRouterID(raw json.RawMessage) json.RawMessage {
	schema := map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &schema)
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok || props == nil {
		props = map[string]any{}
	}
	if _, exists := props["router_id"]; !exists {
		props["router_id"] = map[string]any{
			"type":        "string",
			"description": "可选目标路由器名称/ID（不传时默认使用当前默认路由器；可先调用 list_routers 查看可用列表）",
		}
	}
	schema["properties"] = props
	b, err := json.Marshal(schema)
	if err != nil {
		return raw
	}
	return b
}

func buildMCPPolicy(entries []mcpToolEntry) *policy.Policy {
	p := policy.DefaultPolicy()
	readTools := make([]string, 0, len(entries))
	writeTools := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Spec.RiskLevel == "write" {
			writeTools = append(writeTools, e.Spec.Name)
		} else {
			readTools = append(readTools, e.Spec.Name)
		}
	}
	p.Rules = append(p.Rules,
		policy.Rule{
			ID:      "ikuai-mcp-readonly-auto",
			OpTypes: []string{string(policy.OpToolCall)},
			Tools:   readTools,
			Verdict: policy.VerdictAuto,
			Reason:  "ikuai MCP read-only telemetry tool",
		},
		policy.Rule{
			ID:      "ikuai-mcp-mutating-confirm",
			OpTypes: []string{string(policy.OpToolCall)},
			Tools:   writeTools,
			Verdict: policy.VerdictNeedHuman,
			Reason:  "router mutating action requires explicit human confirmation",
		},
	)
	return p
}

func initMCPServer() {
	mcpOnce.Do(func() {
		entries, entryMap := buildMCPToolEntries()
		mcpEntries = entries
		mcpEntryMap = entryMap

		specs := make(map[string]agentcore.ToolSpecMeta, len(entries))
		for _, e := range entries {
			specs[e.Spec.Name] = e.Spec
		}

		tc, err := agentcore.NewToolChainWithPolicy(buildMCPPolicy(entries), specs, executeMCPRawTool)
		if err != nil {
			logx.Error("init MCP ToolChain failed", logx.ErrKey, err)
			return
		}
		mcpToolChainInst = tc

		mcpSrv := mcpserver.NewMCPServer(
			mcpServerName,
			currentServerVersion(),
			mcpserver.WithToolCapabilities(false),
			mcpserver.WithInstructions(mcpInstructionsText),
			mcpserver.WithRecovery(),
		)
		for _, entry := range entries {
			entry := entry
			isRead := entry.Spec.RiskLevel != "write"
			mcpTool := mcp.NewTool(
				entry.Spec.Name,
				mcp.WithToolTitle(entry.Title),
				mcp.WithDescription(entry.Spec.Description),
				mcp.WithRawInputSchema(entry.RawSchema),
				mcp.WithReadOnlyHintAnnotation(isRead),
				mcp.WithDestructiveHintAnnotation(!isRead),
				mcp.WithIdempotentHintAnnotation(entry.IdempotentHint),
				mcp.WithOpenWorldHintAnnotation(false),
			)
			mcpSrv.AddTool(mcpTool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return handleMCPToolCall(ctx, entry, req)
			})
		}

		mcpServerInst = mcpSrv
		mcpHTTPInst = mcpserver.NewStreamableHTTPServer(
			mcpSrv,
			mcpserver.WithEndpointPath(mcpEndpointPath),
			mcpserver.WithDisableLocalhostProtection(true),
			mcpserver.WithHeartbeatInterval(20*time.Second),
			mcpserver.WithMaxRequestBodyBytes(2<<20),
		)
	})
}

func getMCPHTTPHandler() *mcpserver.StreamableHTTPServer {
	initMCPServer()
	return mcpHTTPInst
}

// MCPServerHandler returns the Hertz handler bridging Streamable HTTP MCP (/api/v1/mcp).
func MCPServerHandler() app.HandlerFunc {
	return adaptor.HertzHandler(getMCPHTTPHandler())
}

func defaultRouterName() string {
	if def := ikuai.GetRegistry().Default(); def != nil {
		return def.Name()
	}
	names := ikuai.GetRegistry().Names()
	if len(names) > 0 {
		sort.Strings(names)
		return names[0]
	}
	return "default"
}

func resolveMCPRouterID(entry mcpToolEntry, args map[string]any, header http.Header) string {
	if entry.Scope == "platform" && entry.Spec.Name == "list_routers" {
		return "platform"
	}
	if rid := agentcore.CleanStr(args["router_id"]); rid != "" {
		return rid
	}
	if header != nil {
		if rid := strings.TrimSpace(header.Get("X-Ikuai-Router")); rid != "" {
			return rid
		}
	}
	if entry.Scope == "platform" {
		return "platform"
	}
	return defaultRouterName()
}

func mcpSessionIDFromContext(ctx context.Context) string {
	if sess := mcpserver.ClientSessionFromContext(ctx); sess != nil {
		if sid := strings.TrimSpace(sess.SessionID()); sid != "" {
			return "mcp_" + sid
		}
	}
	return "mcp_" + uuid.NewString()[:10]
}

func handleMCPToolCall(ctx context.Context, entry mcpToolEntry, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if args == nil {
		args = map[string]any{}
	}
	argsBytes, err := json.Marshal(args)
	if err != nil {
		return mcp.NewToolResultError("invalid tool arguments: " + err.Error()), nil
	}
	argsJSON := string(argsBytes)
	routerID := resolveMCPRouterID(entry, args, req.Header)
	sid := mcpSessionIDFromContext(ctx)

	callCtx := agentcore.WithExecMeta(ctx, &agentcore.ExecutionContext{
		CallID:    fmt.Sprintf("mcp_%s_%s", entry.Spec.Name, uuid.NewString()[:8]),
		SessionID: sid,
		RouterID:  routerID,
		Caller:    "mcp",
	})

	res, rec, execErr := mcpToolChainInst.Do(callCtx, invoke.Call{
		Server: routerID,
		Name:   entry.Spec.Name,
		Args:   argsJSON,
		Caller: "mcp",
	})

	if execErr != nil {
		var deny *invoke.DenyError
		isChainDenied := !rec.Allowed && stderrors.As(execErr, &deny)
		isApprovalBlock := isChainDenied && (deny.Stage == "audit_gate" || deny.Stage == "human_approval_gate")

		// Write tools MUST pass through ToolChain's audit_gate (mutating_tool_guard)
		// and human_approval_gate first. Only when approval/redline stages blocked
		// direct execution (and registry/arg validation passed) do we persist a
		// durable AIPendingAction for explicit human confirmation in the UI.
		if entry.Spec.RiskLevel == "write" && isApprovalBlock {
			if entry.Spec.Validate != nil {
				if verr := entry.Spec.Validate(args); verr != nil {
					return mcp.NewToolResultError(logredact.Redact(verr.Error())), nil
				}
			}
			act, propErr := proposeWriteTool(ctx, sid, routerID, entry.Spec.Name, argsJSON)
			if propErr != nil {
				return mcp.NewToolResultError(logredact.Redact(propErr.Error())), nil
			}
			payload := map[string]any{
				"status":                      "pending_human_confirmation",
				"requires_human_confirmation": true,
				"action_id":                   act.ID,
				"router_id":                   act.RouterID,
				"tool_name":                   act.ToolName,
				"title":                       act.Title,
				"summary":                     act.Summary,
				"expires_at":                  act.ExpiresAt.Format(time.RFC3339),
				"message":                     "该操作属于路由器变更操作，已创建待审批动作，请管理员在 iKuai 管理后台确认执行，或稍后使用 list_pending_actions 查询审批状态。",
			}
			b, _ := json.MarshalIndent(payload, "", "  ")
			return mcpStructuredResult(payload, string(b)), nil
		}

		errMsg := logredact.Redact(execErr.Error())
		if isChainDenied && strings.TrimSpace(deny.Reason) != "" {
			errMsg = logredact.Redact(deny.Reason)
		}
		return mcp.NewToolResultError(errMsg), nil
	}

	return mcpTextOrJSONResult(res.Text), nil
}

func mcpStructuredResult(structured any, text string) *mcp.CallToolResult {
	res := mcp.NewToolResultText(text)
	res.StructuredContent = structured
	return res
}

func mcpTextOrJSONResult(text string) *mcp.CallToolResult {
	trimmed := strings.TrimSpace(text)
	var obj map[string]any
	if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &obj) == nil {
		return mcpStructuredResult(obj, text)
	}
	return mcp.NewToolResultText(text)
}

func executeMCPRawTool(ctx context.Context, routerName, toolName, argsJSON string) (string, error) {
	switch toolName {
	case "list_routers":
		rs, err := routerSvc().List(ctx)
		if err != nil {
			return "", err
		}
		defName := defaultRouterName()
		items := make([]map[string]any, 0, len(rs))
		for _, r := range rs {
			status := r.LastStatus
			if m := ikuai.GetRegistry().Get(r.Name); m != nil && m.IsConnected() {
				status = "online"
			} else if status == "" {
				status = "offline"
			}
			item := map[string]any{
				"router_id":  r.Name,
				"name":       r.Name,
				"comment":    r.Comment,
				"mode":       r.Mode,
				"online":     status == "online",
				"status":     status,
				"latency_ms": r.LastLatency,
				"is_default": r.Name == defName,
			}
			if r.Mode != "agent" {
				if m := ikuai.GetRegistry().Get(r.Name); m != nil {
					item["host"] = m.BaseHost()
				}
			}
			items = append(items, item)
		}
		b, _ := json.Marshal(map[string]any{
			"default_router": defName,
			"total":          len(items),
			"routers":        items,
		})
		return string(b), nil

	case "list_pending_actions":
		var args struct {
			RouterID string `json:"router_id"`
			Status   string `json:"status"`
			Limit    int    `json:"limit"`
		}
		_ = json.Unmarshal([]byte(argsJSON), &args)
		if args.Limit <= 0 || args.Limit > 200 {
			args.Limit = 30
		}
		gdb := db.GetDB()
		if gdb == nil {
			return `{"total":0,"actions":[]}`, nil
		}
		q := gdb.WithContext(ctx).Order("created_at DESC").Limit(args.Limit)
		if rid := strings.TrimSpace(args.RouterID); rid != "" {
			q = q.Where("router_id = ?", rid)
		}
		if st := strings.ToLower(strings.TrimSpace(args.Status)); st != "" {
			q = q.Where("status = ?", st)
		}
		var rows []model.AIPendingAction
		if err := q.Find(&rows).Error; err != nil {
			return "", err
		}
		actions := make([]PendingAction, 0, len(rows))
		pendingCount := 0
		for i := range rows {
			pa := pendingActionFromRow(&rows[i])
			if pa.Status == "pending" {
				pendingCount++
			}
			actions = append(actions, pa)
		}
		b, _ := json.Marshal(map[string]any{
			"total":         len(actions),
			"pending_count": pendingCount,
			"actions":       actions,
		})
		return string(b), nil

	case "list_timed_blocks":
		var args struct {
			RouterID string `json:"router_id"`
			Status   string `json:"status"`
			Limit    int    `json:"limit"`
		}
		_ = json.Unmarshal([]byte(argsJSON), &args)
		if args.Limit <= 0 || args.Limit > 200 {
			args.Limit = 50
		}
		gdb := db.GetDB()
		if gdb == nil {
			return `{"total":0,"blocks":[]}`, nil
		}
		q := gdb.WithContext(ctx).Order("id DESC").Limit(args.Limit)
		if rid := strings.TrimSpace(args.RouterID); rid != "" {
			q = q.Where("router_name = ?", rid)
		}
		if st := strings.TrimSpace(args.Status); st != "" {
			q = q.Where("status = ?", st)
		}
		var rows []model.TimedClientBlock
		if err := q.Find(&rows).Error; err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{
			"total":  len(rows),
			"blocks": rows,
		})
		return string(b), nil

	case "list_audit_logs":
		var args struct {
			RouterID string `json:"router_id"`
			Limit    int    `json:"limit"`
		}
		_ = json.Unmarshal([]byte(argsJSON), &args)
		if args.Limit <= 0 || args.Limit > 200 {
			args.Limit = 30
		}
		gdb := db.GetDB()
		if gdb == nil {
			return `{"total":0,"logs":[]}`, nil
		}
		q := gdb.WithContext(ctx).Order("id DESC").Limit(args.Limit)
		if rid := strings.TrimSpace(args.RouterID); rid != "" {
			q = q.Where("router_id = ?", rid)
		}
		var rows []model.AuditLog
		if err := q.Find(&rows).Error; err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{
			"total": len(rows),
			"logs":  rows,
		})
		return string(b), nil

	case "list_agent_invocations":
		var args struct {
			RouterID string `json:"router_id"`
			ToolName string `json:"tool_name"`
			Limit    int    `json:"limit"`
		}
		_ = json.Unmarshal([]byte(argsJSON), &args)
		if args.Limit <= 0 || args.Limit > 200 {
			args.Limit = 30
		}
		gdb := db.GetDB()
		if gdb == nil {
			return `{"total":0,"invocations":[]}`, nil
		}
		q := gdb.WithContext(ctx).Order("id DESC").Limit(args.Limit)
		if rid := strings.TrimSpace(args.RouterID); rid != "" {
			q = q.Where("router_id = ?", rid)
		}
		if tn := strings.TrimSpace(args.ToolName); tn != "" {
			q = q.Where("tool_name = ?", tn)
		}
		var rows []model.AIInvocationLog
		if err := q.Find(&rows).Error; err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{
			"total":       len(rows),
			"invocations": rows,
		})
		return string(b), nil

	case "list_network_interfaces":
		m := ikuai.GetRegistry().Get(routerName)
		if m == nil {
			return "", toolfail.New(toolfail.ClassNotFound, "router_missing", fmt.Sprintf("router %q not found", routerName))
		}
		wanRaw, wanErr := m.RawCall(ctx, "GET", "/interfaces/wan-config", nil, nil, false)
		lanRaw, lanErr := m.RawCall(ctx, "GET", "/interfaces/lan-config", nil, nil, false)
		if wanErr != nil && lanErr != nil {
			return "", wanErr
		}
		out := map[string]any{
			"router_id": routerName,
			"wan":       parseJSONAny(string(wanRaw)),
			"lan":       parseJSONAny(string(lanRaw)),
		}
		if wanErr != nil {
			out["wan_error"] = wanErr.Error()
		}
		if lanErr != nil {
			out["lan_error"] = lanErr.Error()
		}
		b, _ := json.Marshal(out)
		return string(b), nil

	default:
		return executeRawRouterTool(ctx, routerName, toolName, argsJSON)
	}
}

type mcpToolInfo struct {
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	RiskLevel   string          `json:"risk_level"`
	Scope       string          `json:"scope"`
	ResourceTag string          `json:"resource_tag"`
	Parameters  json.RawMessage `json:"parameters"`
	Annotations map[string]bool `json:"annotations"`
}

// GetMCPInfo returns structured metadata and the full MCP tool catalog for UI and integrations.
func GetMCPInfo(ctx context.Context, c *app.RequestContext) {
	initMCPServer()

	authEnabled := conf.GlobalConfig != nil && conf.GlobalConfig.Auth.APIKey != ""
	toolList := make([]mcpToolInfo, 0, len(mcpEntries))
	readCount, writeCount := 0, 0
	for _, e := range mcpEntries {
		isRead := e.Spec.RiskLevel != "write"
		if isRead {
			readCount++
		} else {
			writeCount++
		}
		toolList = append(toolList, mcpToolInfo{
			Name:        e.Spec.Name,
			Title:       e.Title,
			Description: e.Spec.Description,
			RiskLevel:   e.Spec.RiskLevel,
			Scope:       e.Scope,
			ResourceTag: e.Spec.ResourceTag,
			Parameters:  e.RawSchema,
			Annotations: map[string]bool{
				"readOnlyHint":    isRead,
				"destructiveHint": !isRead,
				"idempotentHint":  e.IdempotentHint,
				"openWorldHint":   false,
			},
		})
	}

	onlineRouters, totalRouters := 0, 0
	if rs, err := routerSvc().List(ctx); err == nil {
		totalRouters = len(rs)
		for _, r := range rs {
			if m := ikuai.GetRegistry().Get(r.Name); m != nil && m.IsConnected() {
				onlineRouters++
			}
		}
	}

	resp.Success(c, map[string]any{
		"enabled":                     true,
		"server_name":                 mcpServerName,
		"server_title":                mcpServerTitle,
		"server_version":              currentServerVersion(),
		"protocol_version":            mcp.LATEST_LEGACY_PROTOCOL_VERSION,
		"supported_protocol_versions": mcp.LegacyProtocolVersions(),
		"transport":                   "streamable-http",
		"endpoint_path":               mcpEndpointPath,
		"auth_enabled":                authEnabled,
		"write_policy":                "human_approval_required",
		"default_router":              defaultRouterName(),
		"router_count":                totalRouters,
		"online_router_count":         onlineRouters,
		"tool_count":                  len(toolList),
		"read_tool_count":             readCount,
		"write_tool_count":            writeCount,
		"instructions":                mcpInstructionsText,
		"tools":                       toolList,
	})
}

type mcpSelfCheckStep struct {
	Name      string         `json:"name"`
	Label     string         `json:"label"`
	Status    string         `json:"status"` // ok | skipped | failed
	LatencyMs int64          `json:"latency_ms"`
	Detail    string         `json:"detail,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

// RunMCPSelfCheck executes a real end-to-end MCP Streamable HTTP handshake,
// tools/list discovery, and live read-only tools/call directly against the
// mounted MCP HTTP handler without exposing any mutating side effects.
func RunMCPSelfCheck(ctx context.Context, c *app.RequestContext) {
	initMCPServer()
	h := getMCPHTTPHandler()
	if h == nil {
		resp.InternalError(c, "MCP server not initialized")
		return
	}

	overallStart := time.Now()
	steps := make([]mcpSelfCheckStep, 0, 5)
	sessionID := ""
	protocolVer := ""
	serverVer := currentServerVersion()

	callRPC := func(rpcID int, method string, params any) (int, http.Header, map[string]any, int64, error) {
		payload := map[string]any{
			"jsonrpc": "2.0",
			"method":  method,
		}
		if method != "notifications/initialized" {
			payload["id"] = rpcID
		}
		if params != nil {
			payload["params"] = params
		}
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, mcpEndpointPath, bytes.NewReader(body))
		req = req.WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		if protocolVer != "" {
			req.Header.Set("MCP-Protocol-Version", protocolVer)
		}
		rec := httptest.NewRecorder()
		start := time.Now()
		h.ServeHTTP(rec, req)
		latency := time.Since(start).Milliseconds()
		if rec.Code >= 400 {
			return rec.Code, rec.Header(), nil, latency, fmt.Errorf("HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
		}
		rawBody := strings.TrimSpace(rec.Body.String())
		if rawBody == "" {
			return rec.Code, rec.Header(), map[string]any{}, latency, nil
		}
		// Extract JSON payload if returned as SSE stream.
		if strings.HasPrefix(rawBody, "event:") || strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
			rawBody = extractFirstSSEData(rawBody)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(rawBody), &out); err != nil {
			return rec.Code, rec.Header(), nil, latency, fmt.Errorf("decode JSON-RPC response: %w", err)
		}
		if errObj, hasErr := out["error"]; hasErr && errObj != nil {
			return rec.Code, rec.Header(), out, latency, fmt.Errorf("JSON-RPC error: %v", errObj)
		}
		return rec.Code, rec.Header(), out, latency, nil
	}

	// Step 1: initialize
	statusCode, hdr, initOut, lat, err := callRPC(1, "initialize", map[string]any{
		"protocolVersion": mcp.LATEST_LEGACY_PROTOCOL_VERSION,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "ikuai-selfcheck", "version": serverVer},
	})
	if err != nil {
		steps = append(steps, mcpSelfCheckStep{Name: "initialize", Label: "MCP 握手 (initialize)", Status: "failed", LatencyMs: lat, Detail: err.Error()})
	} else {
		sessionID = hdr.Get("Mcp-Session-Id")
		if resMap, ok := initOut["result"].(map[string]any); ok {
			if pv, ok := resMap["protocolVersion"].(string); ok {
				protocolVer = pv
			}
			if si, ok := resMap["serverInfo"].(map[string]any); ok {
				if sv, ok := si["version"].(string); ok && sv != "" {
					serverVer = sv
				}
			}
		}
		steps = append(steps, mcpSelfCheckStep{
			Name:      "initialize",
			Label:     "MCP 握手 (initialize)",
			Status:    "ok",
			LatencyMs: lat,
			Detail:    fmt.Sprintf("HTTP %d · 协议 %s · 会话已建立", statusCode, protocolVer),
			Data:      map[string]any{"http_status": statusCode, "protocol_version": protocolVer, "session_id_present": sessionID != ""},
		})
	}

	// Step 2: notifications/initialized
	if steps[0].Status == "ok" {
		st, _, _, lat2, err2 := callRPC(0, "notifications/initialized", nil)
		if err2 != nil {
			steps = append(steps, mcpSelfCheckStep{Name: "initialized", Label: "会话就绪通知 (notifications/initialized)", Status: "failed", LatencyMs: lat2, Detail: err2.Error()})
		} else {
			steps = append(steps, mcpSelfCheckStep{
				Name:      "initialized",
				Label:     "会话就绪通知 (notifications/initialized)",
				Status:    "ok",
				LatencyMs: lat2,
				Detail:    fmt.Sprintf("HTTP %d · 通道就绪", st),
			})
		}
	} else {
		steps = append(steps, mcpSelfCheckStep{Name: "initialized", Label: "会话就绪通知 (notifications/initialized)", Status: "skipped", Detail: "握手未通过，已跳过"})
	}

	// Step 3: tools/list
	discoveredCount := 0
	readCount, writeCount := 0, 0
	if steps[1].Status == "ok" {
		_, _, listOut, lat3, err3 := callRPC(2, "tools/list", map[string]any{})
		if err3 != nil {
			steps = append(steps, mcpSelfCheckStep{Name: "tools_list", Label: "工具清单发现 (tools/list)", Status: "failed", LatencyMs: lat3, Detail: err3.Error()})
		} else if resMap, ok := listOut["result"].(map[string]any); ok {
			if tools, ok := resMap["tools"].([]any); ok {
				discoveredCount = len(tools)
				for _, rawT := range tools {
					if tm, ok := rawT.(map[string]any); ok {
						if ann, ok := tm["annotations"].(map[string]any); ok {
							if ro, ok := ann["readOnlyHint"].(bool); ok && ro {
								readCount++
							} else {
								writeCount++
							}
						}
					}
				}
			}
		}
		steps = append(steps, mcpSelfCheckStep{
			Name:      "tools_list",
			Label:     "工具清单发现 (tools/list)",
			Status:    "ok",
			LatencyMs: lat3,
			Detail:    fmt.Sprintf("发现 %d 个工具（只读自动执行 %d / 变更人工审批 %d）", discoveredCount, readCount, writeCount),
			Data:      map[string]any{"tool_count": discoveredCount, "read_tool_count": readCount, "write_tool_count": writeCount},
		})
	} else {
		steps = append(steps, mcpSelfCheckStep{Name: "tools_list", Label: "工具清单发现 (tools/list)", Status: "skipped", Detail: "前置步骤未通过，已跳过"})
	}

	// Step 4: tools/call -> list_routers
	if steps[2].Status == "ok" {
		_, _, callOut, lat4, err4 := callRPC(3, "tools/call", map[string]any{
			"name":      "list_routers",
			"arguments": map[string]any{},
		})
		if err4 != nil {
			steps = append(steps, mcpSelfCheckStep{Name: "call_list_routers", Label: "工具调用验证 (list_routers)", Status: "failed", LatencyMs: lat4, Detail: err4.Error()})
		} else {
			routerCount := 0
			summaryText := ""
			if resMap, ok := callOut["result"].(map[string]any); ok {
				if sc, ok := resMap["structuredContent"].(map[string]any); ok {
					if n, ok := sc["total"].(float64); ok {
						routerCount = int(n)
					}
				}
				summaryText = summarizeMCPContent(resMap)
			}
			steps = append(steps, mcpSelfCheckStep{
				Name:      "call_list_routers",
				Label:     "工具调用验证 (list_routers)",
				Status:    "ok",
				LatencyMs: lat4,
				Detail:    fmt.Sprintf("已通过 ToolChain 返回 %d 台路由器信息", routerCount),
				Data:      map[string]any{"router_count": routerCount, "preview": summaryText},
			})
		}
	} else {
		steps = append(steps, mcpSelfCheckStep{Name: "call_list_routers", Label: "工具调用验证 (list_routers)", Status: "skipped", Detail: "前置步骤未通过，已跳过"})
	}

	// Step 5: tools/call -> get_overview (live router telemetry if any router is online)
	defName := defaultRouterName()
	defMgr := ikuai.GetRegistry().Get(defName)
	if steps[3].Status == "ok" && defMgr != nil && defMgr.IsConnected() {
		_, _, ovOut, lat5, err5 := callRPC(4, "tools/call", map[string]any{
			"name":      "get_overview",
			"arguments": map[string]any{"router_id": defName},
		})
		if err5 != nil {
			steps = append(steps, mcpSelfCheckStep{Name: "call_get_overview", Label: fmt.Sprintf("实机总览验证 (get_overview @ %s)", defName), Status: "failed", LatencyMs: lat5, Detail: err5.Error()})
		} else {
			preview := ""
			if resMap, ok := ovOut["result"].(map[string]any); ok {
				preview = summarizeMCPContent(resMap)
			}
			steps = append(steps, mcpSelfCheckStep{
				Name:      "call_get_overview",
				Label:     fmt.Sprintf("实机总览验证 (get_overview @ %s)", defName),
				Status:    "ok",
				LatencyMs: lat5,
				Detail:    "成功通过 MCP ToolChain 拉取实时路由器总览",
				Data:      map[string]any{"router_id": defName, "preview": preview},
			})
		}
	} else {
		steps = append(steps, mcpSelfCheckStep{
			Name:   "call_get_overview",
			Label:  fmt.Sprintf("实机总览验证 (get_overview @ %s)", defName),
			Status: "skipped",
			Detail: "当前无在线路由器，已跳过实机总览探测",
		})
	}

	// Terminate temporary self-check session cleanly.
	if sessionID != "" {
		delReq := httptest.NewRequest(http.MethodDelete, mcpEndpointPath, nil)
		delReq = delReq.WithContext(ctx)
		delReq.Header.Set("Mcp-Session-Id", sessionID)
		if protocolVer != "" {
			delReq.Header.Set("MCP-Protocol-Version", protocolVer)
		}
		h.ServeHTTP(httptest.NewRecorder(), delReq)
	}

	allOK := true
	for _, s := range steps {
		if s.Status == "failed" {
			allOK = false
		}
	}

	resp.Success(c, map[string]any{
		"ok":               allOK,
		"total_latency_ms": time.Since(overallStart).Milliseconds(),
		"server_name":      mcpServerName,
		"server_version":   serverVer,
		"protocol_version": protocolVer,
		"default_router":   defName,
		"tool_count":       discoveredCount,
		"read_tool_count":  readCount,
		"write_tool_count": writeCount,
		"steps":            steps,
	})
}

func extractFirstSSEData(raw string) string {
	lines := strings.Split(raw, "\n")
	var buf strings.Builder
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			if buf.Len() > 0 {
				buf.WriteByte('\n')
			}
			buf.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		} else if buf.Len() > 0 && line == "" {
			break
		}
	}
	if buf.Len() > 0 {
		return buf.String()
	}
	return raw
}

func summarizeMCPContent(resMap map[string]any) string {
	content, ok := resMap["content"].([]any)
	if !ok || len(content) == 0 {
		return ""
	}
	first, ok := content[0].(map[string]any)
	if !ok {
		return ""
	}
	txt, _ := first["text"].(string)
	if len(txt) > 180 {
		return txt[:180] + "..."
	}
	return txt
}
