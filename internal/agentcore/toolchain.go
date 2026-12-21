package agentcore

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/oagentkit/guardx/fence"
	"github.com/oagentkit/guardx/injectband"
	"github.com/oagentkit/guardx/invoke"
	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/guardx/permgate"
	"github.com/oagentkit/guardx/toolfail"
	"github.com/oagentkit/obs/audit"
	"github.com/oagentkit/toolgate/policy"
	"github.com/oekit/concurrency/retry"
	"github.com/oekit/logx"
	"github.com/yi-nology/goagent-kernel/sideeffect"
	rtchat "github.com/yi-nology/goagent-runtime/chat"
	"github.com/yi-nology/goagent-runtime/pipeline"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

// ToolSpecMeta describes static risk, approval, retry-safety, resource ownership,
// JSON schema, and validation rules for a tool registered on the non-bypassable chain.
type ToolSpecMeta struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	RiskLevel   string // read | write
	ResourceTag string // resource namespace suffix (e.g. "acl", "wol", "dnat", "wan")
	RetrySafety sideeffect.RetrySafety
	Validate    func(args map[string]any) error
}

// ExecutionContext carries per-invocation audit metadata across the chain boundary.
type ExecutionContext struct {
	CallID                string
	SessionID             string
	RouterID              string
	Caller                string // "llm_react" | "sop_workflow" | "mcp" | "human_confirm"
	AllowWriteDirect      bool   // true ONLY for explicit human confirmation
	NeutralizedInjections int
	RefusedStages         []invoke.StageResult
}

type execCtxKey struct{}

func WithExecMeta(ctx context.Context, meta *ExecutionContext) context.Context {
	return context.WithValue(ctx, execCtxKey{}, meta)
}

func ExecMetaFrom(ctx context.Context) *ExecutionContext {
	if m, ok := ctx.Value(execCtxKey{}).(*ExecutionContext); ok {
		return m
	}
	return nil
}

// ToolChain wraps an immutable oagentkit/guardx/invoke.Chain wired with
// toolgate/policy audit gate, guardx/permgate, obs/audit structured logging,
// concurrency/retry (read-only), logredact, injectband, prompt-injection fencing,
// budget ceiling enforcement, and durable AIInvocationLog journaling.
type ToolChain struct {
	chain      *invoke.Chain
	specs      map[string]ToolSpecMeta
	policyGate *policy.Gate
	permSvc    *permgate.Service
	auditLog   *audit.Logger
}

const MaxToolResultBytes = 6000

func schemaObj(props map[string]any, required []string) json.RawMessage {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	b, _ := json.Marshal(m)
	return b
}

func strSchema(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func intSchema(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

func DefaultToolSpecs() map[string]ToolSpecMeta {
	return map[string]ToolSpecMeta{
		// Read-only tools (auto-executed inside LLM ReAct / SOP steps).
		"get_overview": {
			Name: "get_overview", Description: "获取当前路由器的实时总览（CPU/内存/连接数/在线终端统计/接口速率）",
			Parameters: schemaObj(map[string]any{}, nil),
			RiskLevel: "read", ResourceTag: "overview", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_online_clients": {
			Name: "list_online_clients", Description: "查询当前在线 IPv4 终端列表（IP、MAC、主机名、上下行流量、连接数）",
			Parameters: schemaObj(map[string]any{"limit": intSchema("返回条数，默认 50")}, nil),
			RiskLevel: "read", ResourceTag: "clients", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_port_mappings": {
			Name: "list_port_mappings", Description: "查询当前路由器的 DNAT 端口映射规则列表",
			Parameters: schemaObj(map[string]any{}, nil),
			RiskLevel: "read", ResourceTag: "dnat", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_docker_containers": {
			Name: "list_docker_containers", Description: "查询路由器上运行的 Docker 容器列表与运行状态",
			Parameters: schemaObj(map[string]any{}, nil),
			RiskLevel: "read", ResourceTag: "docker", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_virtual_machines": {
			Name: "list_virtual_machines", Description: "查询路由器上的 QEMU/KVM 虚拟机列表、资源占用与运行状态",
			Parameters: schemaObj(map[string]any{}, nil),
			RiskLevel: "read", ResourceTag: "qemu", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_disk_partitions": {
			Name: "list_disk_partitions", Description: "查询路由器物理磁盘、分区容量使用率、文件系统与业务用途绑定状态",
			Parameters: schemaObj(map[string]any{}, nil),
			RiskLevel: "read", ResourceTag: "disk", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_api_tokens": {
			Name: "list_api_tokens", Description: "查询路由器已创建的 API Token 列表、权限与有效期状态",
			Parameters: schemaObj(map[string]any{}, nil),
			RiskLevel: "read", ResourceTag: "api-tokens", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_files": {
			Name: "list_files", Description: "浏览路由器指定存储路径下的目录与文件列表",
			Parameters: schemaObj(map[string]any{"path": strSchema("绝对路径，默认 /")}, nil),
			RiskLevel: "read", ResourceTag: "files", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_packet_captures": {
			Name: "list_packet_captures", Description: "查询路由器抓包任务列表与状态",
			Parameters: schemaObj(map[string]any{}, nil),
			RiskLevel: "read", ResourceTag: "tcpdump", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_arp_bindings": {
			Name: "list_arp_bindings", Description: "查询路由器 ARP 绑定表与防蹭网绑定状态",
			Parameters: schemaObj(map[string]any{"keyword": strSchema("可选搜索关键字")}, nil),
			RiskLevel: "read", ResourceTag: "arp", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_wol_devices": {
			Name: "list_wol_devices", Description: "查询已录入的远程开机 (WOL) 设备列表",
			Parameters: schemaObj(map[string]any{}, nil),
			RiskLevel: "read", ResourceTag: "wol", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"get_health_score": {
			Name: "get_health_score", Description: "获取路由器综合健康分、WAN 链路质量与异常体检项",
			Parameters: schemaObj(map[string]any{}, nil),
			RiskLevel: "read", ResourceTag: "health", RetrySafety: sideeffect.RetrySafetySafe,
		},

		// Write-proposal tools (structurally blocked from auto-execution; require human confirm).
		"block_client": {
			Name: "block_client", Description: "提议封禁指定 MAC 地址的终端（需用户确认后才会下发到路由器）",
			Parameters: schemaObj(map[string]any{
				"mac":     strSchema("终端 MAC 地址，例如 aa:bb:cc:dd:ee:ff"),
				"minutes": intSchema("封禁时长（分钟），0 表示永久封禁，默认 60"),
				"reason":  strSchema("封禁原因说明"),
			}, []string{"mac"}),
			RiskLevel: "write", ResourceTag: "mac-filter", RetrySafety: sideeffect.RetrySafetyUnsafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["mac"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_mac", "block_client requires valid mac")
				}
				return nil
			},
		},
		"unblock_client": {
			Name: "unblock_client", Description: "提议解封指定 MAC 地址的终端（需用户确认）",
			Parameters: schemaObj(map[string]any{"mac": strSchema("终端 MAC 地址")}, []string{"mac"}),
			RiskLevel: "write", ResourceTag: "mac-filter", RetrySafety: sideeffect.RetrySafetySafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["mac"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_mac", "unblock_client requires valid mac")
				}
				return nil
			},
		},
		"kick_client": {
			Name: "kick_client", Description: "提议将在线终端踢下线（需用户确认）",
			Parameters: schemaObj(map[string]any{
				"ip_addr": strSchema("终端 IP 地址"),
				"mac":     strSchema("终端 MAC 地址（可选）"),
			}, []string{"ip_addr"}),
			RiskLevel: "write", ResourceTag: "auth-session", RetrySafety: sideeffect.RetrySafetyUnsafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["ip_addr"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_ip", "kick_client requires ip_addr")
				}
				return nil
			},
		},
	"wake_wol": {
			Name: "wake_wol", Description: "提议发送 Wake-on-LAN 魔术包唤醒指定设备（需用户确认）",
			Parameters: schemaObj(map[string]any{
				"device": strSchema("已登记的设备名称"),
				"mac":    strSchema("目标设备 MAC 地址（如果未传 device 则必填）"),
			}, nil),
			RiskLevel: "write", ResourceTag: "wol", RetrySafety: sideeffect.RetrySafetySafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["device"]) == "" && CleanStr(args["mac"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_target", "wake_wol requires device or mac")
				}
				return nil
			},
		},
		"create_port_mapping": {
			Name: "create_port_mapping", Description: "提议新增一条 DNAT 端口映射规则（需用户确认）",
			Parameters: schemaObj(map[string]any{
				"wan_port": strSchema("外部端口，例如 8080"),
				"lan_addr": strSchema("内网目标 IP，例如 10.10.30.29"),
				"lan_port": strSchema("内网目标端口，例如 80"),
				"protocol": strSchema("协议：tcp | udp | tcp+udp，默认 tcp+udp"),
				"comment":  strSchema("备注说明"),
			}, []string{"wan_port", "lan_addr", "lan_port"}),
			RiskLevel: "write", ResourceTag: "dnat", RetrySafety: sideeffect.RetrySafetyUnsafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["wan_port"]) == "" || CleanStr(args["lan_addr"]) == "" || CleanStr(args["lan_port"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_ports", "create_port_mapping requires wan_port, lan_addr, lan_port")
				}
				return nil
			},
		},
		"reconnect_wan": {
			Name: "reconnect_wan", Description: "提议重拨指定 WAN 接口（需用户确认）",
			Parameters: schemaObj(map[string]any{"interface_id": intSchema("WAN 接口 ID，默认 1")}, nil),
			RiskLevel: "write", ResourceTag: "wan-link", RetrySafety: sideeffect.RetrySafetyUnsafe,
		},
	}
}

func resourceKeyFromArgs(routerID, tag string, rawArgs []byte) string {
	base := routerID + "/" + tag
	if len(rawArgs) == 0 {
		return base
	}
	var m map[string]any
	if json.Unmarshal(rawArgs, &m) != nil {
		return base
	}
	for _, k := range []string{"mac", "ip_addr", "wan_port", "device", "interface_id"} {
		if v := CleanStr(m[k]); v != "" {
			return base + ":" + v
		}
	}
	return base
}

// DefaultPolicy builds the iKuai toolgate/policy ruleset on top of policy.DefaultPolicy.
func DefaultPolicy() *policy.Policy {
	p := policy.DefaultPolicy()
	readTools := []string{"get_overview", "list_online_clients", "list_port_mappings", "list_docker_containers", "list_virtual_machines", "list_disk_partitions", "list_api_tokens", "list_files", "list_packet_captures", "list_arp_bindings", "list_wol_devices", "get_health_score"}
	p.Rules = append(p.Rules, policy.Rule{
		ID:      "ikuai-readonly-auto",
		OpTypes: []string{string(policy.OpToolCall)},
		Tools:   readTools,
		Verdict: policy.VerdictAuto,
		Reason:  "ikuai read-only telemetry tool",
	})
	writeTools := []string{"block_client", "unblock_client", "kick_client", "wake_wol", "create_port_mapping", "reconnect_wan"}
	p.Rules = append(p.Rules, policy.Rule{
		ID:      "ikuai-mutating-confirm",
		OpTypes: []string{string(policy.OpToolCall)},
		Tools:   writeTools,
		Verdict: policy.VerdictNeedHuman,
		Reason:  "router mutating action requires explicit human confirmation",
	})
	return p
}

func CleanStr(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "<nil>" {
		return ""
	}
	return s
}

// NewToolChain constructs the non-bypassable invoke.Chain integrating:
// registry → toolgate/policy → arg_guard → permgate & human approval gate → retry/redact/fence handler.
func NewToolChain(specs map[string]ToolSpecMeta, rawHandler func(ctx context.Context, routerID string, name string, argsJSON string) (string, error)) (*ToolChain, error) {
	return NewToolChainWithPolicy(DefaultPolicy(), specs, rawHandler)
}

// NewToolChainWithPolicy constructs a non-bypassable invoke.Chain with an explicit
// policy ruleset and tool spec registry (e.g., for the MCP server surface).
func NewToolChainWithPolicy(
	p *policy.Policy,
	specs map[string]ToolSpecMeta,
	rawHandler func(ctx context.Context, routerID string, name string, argsJSON string) (string, error),
) (*ToolChain, error) {
	if specs == nil {
		specs = DefaultToolSpecs()
	}
	if p == nil {
		p = DefaultPolicy()
	}
	gate := policy.NewGate(p, nil)
	permSvc := &permgate.Service{}
	auditLog := audit.New(logx.NewAuditLogger("ikuai-agent-audit"), "ikuai-agent")

	recordStageRefusal := func(ctx context.Context, stage, reason string) {
		if meta := ExecMetaFrom(ctx); meta != nil {
			meta.RefusedStages = append(meta.RefusedStages, invoke.StageResult{
				Stage:  stage,
				Allow:  false,
				Reason: reason,
			})
		}
	}

	// Stage 1: Registry & Risk Policy (rejects unknown tools).
	registryStage := invoke.StageFunc{
		StageName: "registry_and_risk",
		Fn: func(ctx context.Context, c invoke.Call) (invoke.Verdict, error) {
			if _, ok := specs[c.Name]; !ok {
				auditLog.Log(audit.Action("tool_refused"), "tool", c.Name, "server", c.Server, "reason", "unregistered")
				reason := "unregistered tool: " + c.Name
				recordStageRefusal(ctx, "registry_and_risk", reason)
				return invoke.Verdict{Allow: false, Reason: reason, Retryable: false}, nil
			}
			return invoke.Verdict{Allow: true, Reason: "registered"}, nil
		},
	}

	// Stage 2: oagentkit/toolgate/policy non-bypassable audit stage.
	// Autonomous callers (LLM / SOP / MCP) are gated by policy.AuditGate so mutating
	// tools hit the mutating redline; explicit human_confirm calls are gated by
	// Stage 4 (human_approval_gate) + audited via obs/audit.
	policyStage := invoke.StageFunc{
		StageName: "audit_gate",
		Fn: func(ctx context.Context, c invoke.Call) (invoke.Verdict, error) {
			meta := ExecMetaFrom(ctx)
			isHumanConfirmed := meta != nil && meta.AllowWriteDirect && meta.Caller == "human_confirm"
			spec, ok := specs[c.Name]
			isMutating := !ok || (spec.RiskLevel == "write" && !isHumanConfirmed)
			mut := isMutating
			dec := gate.Decide(ctx, policy.Op{
				Type:     policy.OpToolCall,
				Tool:     c.Name,
				Mutating: &mut,
			})
			if dec.Verdict != policy.VerdictAuto {
				auditLog.Log(audit.Action("tool_policy"), "tool", c.Name, "verdict", string(dec.Verdict), "decider", string(dec.Decider), "rule", dec.RuleID, "reason", dec.Reason)
			}
			if dec.Verdict == policy.VerdictDeny {
				recordStageRefusal(ctx, "audit_gate", dec.Reason)
				return invoke.Verdict{Allow: false, Reason: dec.Reason, Retryable: false}, nil
			}
			if dec.Verdict == policy.VerdictNeedHuman && !isHumanConfirmed {
				recordStageRefusal(ctx, "audit_gate", dec.Reason)
				return invoke.Verdict{Allow: false, Reason: dec.Reason, Retryable: false}, nil
			}
			return invoke.Verdict{Allow: true, Reason: string(dec.Verdict)}, nil
		},
	}

	// Stage 3: Static Argument Validation.
	argStage := invoke.StageFunc{
		StageName: "arg_guard",
		Fn: func(ctx context.Context, c invoke.Call) (invoke.Verdict, error) {
			spec, ok := specs[c.Name]
			if !ok || spec.Validate == nil {
				return invoke.Verdict{Allow: true, Reason: "no_extra_schema"}, nil
			}
			args := map[string]any{}
			if strings.TrimSpace(c.Args) != "" {
				if err := json.Unmarshal([]byte(c.Args), &args); err != nil {
					recordStageRefusal(ctx, "arg_guard", "invalid JSON arguments")
					return invoke.Verdict{Allow: false, Reason: "invalid JSON arguments", Retryable: false}, nil
				}
			}
			if err := spec.Validate(args); err != nil {
				recordStageRefusal(ctx, "arg_guard", err.Error())
				return invoke.Verdict{Allow: false, Reason: err.Error(), Retryable: false}, nil
			}
			return invoke.Verdict{Allow: true, Reason: "schema_ok"}, nil
		},
	}

	// Stage 4: Human Confirmation Gate (structurally prevents LLM/MCP from executing write tools directly).
	approvalStage := invoke.StageFunc{
		StageName: "human_approval_gate",
		Fn: func(ctx context.Context, c invoke.Call) (invoke.Verdict, error) {
			spec := specs[c.Name]
			if spec.RiskLevel != "write" {
				return invoke.Verdict{Allow: true, Reason: "read_only_auto"}, nil
			}
			meta := ExecMetaFrom(ctx)
			if meta == nil || !meta.AllowWriteDirect || meta.Caller != "human_confirm" {
				auditLog.Log(audit.Action("tool_pending_approval"), "tool", c.Name, "server", c.Server, "caller", c.Caller)
				reason := "write tool requires explicit human confirmation"
				recordStageRefusal(ctx, "human_approval_gate", reason)
				return invoke.Verdict{Allow: false, Reason: reason, Retryable: false}, nil
			}
			return invoke.Verdict{Allow: true, Reason: "human_confirmed"}, nil
		},
	}

	// Immutable execution handler using oekit/concurrency/retry (read-only only) + logredact + injectband + fence.
	handler := func(ctx context.Context, c invoke.Call) (invoke.Result, error) {
		spec := specs[c.Name]
		maxAttempts := 1
		if spec.RiskLevel == "read" {
			maxAttempts = 2 // At most 1 retry for transient network failures on read-only tools.
		}

		out, err := retry.DoValue(ctx, retry.Config{
			Attempts:    maxAttempts,
			Delay:       150 * time.Millisecond,
			MaxDelay:    300 * time.Millisecond,
			Exponential: true,
			JitterRatio: 0.2,
			Retryable:   toolfail.Retryable,
		}, func(_ int) (string, error) {
			return rawHandler(ctx, c.Server, c.Name, c.Args)
		})
		if err != nil {
			cls := toolfail.Classify(err)
			redactedErr := logredact.Redact(err.Error())
			wrapped := toolfail.New(cls, c.Name+"_err", redactedErr).WithCause(err)
			return invoke.Result{}, wrapped
		}

		// Scrub any accidental credentials before returning to LLM, MCP client, or audit log.
		safeOut := logredact.Redact(out)

		// Human-confirmed or MCP JSON callers receive redacted, injection-sanitized
		// text without internal <system-reminder> XML wrappers, while LLM/SOP callers
		// enforce full prompt-injection fencing + injectband channel wrapping.
		meta := ExecMetaFrom(ctx)
		if meta != nil && (meta.Caller == "human_confirm" || meta.Caller == "mcp") {
			if meta.Caller == "mcp" {
				safeOut = injectband.SanitizeBody(safeOut)
			}
			if len(safeOut) > MaxToolResultBytes {
				safeOut = safeOut[:MaxToolResultBytes] + "\n...(truncated)"
			}
			auditLog.Log(audit.Action("tool_executed"), "tool", c.Name, "server", c.Server, "bytes", len(safeOut), "caller", meta.Caller)
			return invoke.Result{Text: safeOut}, nil
		}

		if len(safeOut) > MaxToolResultBytes {
			safeOut = safeOut[:MaxToolResultBytes] + "\n...(truncated by tool output budget)"
		}

		// Neutralize untrusted router text against prompt injection (hostnames, comments, logs)
		// and wrap in injectband source marker so out-of-band telemetry cannot forge system blocks.
		escaped := fence.EscapeUntrusted(safeOut)
		fenced, neutralized := fence.Data("router_tool_output:"+c.Name, escaped)
		banded := injectband.Wrap("router_tool_"+c.Name, fenced)
		if meta != nil && neutralized > 0 {
			meta.NeutralizedInjections += neutralized
		}
		return invoke.Result{Text: banded}, nil
	}

	tc := &ToolChain{
		specs:      specs,
		policyGate: gate,
		permSvc:    permSvc,
		auditLog:   auditLog,
	}
	chain, err := invoke.NewChain(handler, []invoke.Stage{registryStage, policyStage, argStage, approvalStage})
	if err != nil {
		return nil, err
	}
	tc.chain = chain
	return tc, nil
}

func (tc *ToolChain) PolicyGate() *policy.Gate { return tc.policyGate }
func (tc *ToolChain) PermGate() *permgate.Service { return tc.permSvc }

// ToolSpecs returns deterministic chat.ToolSpec descriptors for the LLM tool surface
// directly from the single source of truth (tc.specs).
func (tc *ToolChain) ToolSpecs() []rtchat.ToolSpec {
	order := []string{
		"get_overview", "list_online_clients", "list_port_mappings",
		"list_docker_containers", "list_virtual_machines", "list_disk_partitions",
		"list_api_tokens", "list_files", "list_packet_captures", "list_arp_bindings", "list_wol_devices", "get_health_score",
		"block_client", "unblock_client", "kick_client",
		"wake_wol", "create_port_mapping", "reconnect_wan",
	}
	out := make([]rtchat.ToolSpec, 0, len(order))
	for _, name := range order {
		spec, ok := tc.specs[name]
		if !ok {
			continue
		}
		mut := spec.RiskLevel == "write"
		out = append(out, rtchat.ToolSpec{
			Name:        spec.Name,
			Description: spec.Description,
			Parameters:  string(spec.Parameters),
			Mutating:    &mut,
		})
	}
	return out
}

// RuntimeTools adapts ToolChain specs into goagent-runtime/pipeline.Tool entries
// with explicit NeedsApproval, Safe, IdempotencyKey, and ResourceKey declarations.
func (tc *ToolChain) RuntimeTools(routerID string, onProposeWrite func(ctx context.Context, sessionID, toolName, argsJSON string) (string, error)) []pipeline.Tool {
	specs := tc.ToolSpecs()
	out := make([]pipeline.Tool, 0, len(specs))
	for _, ts := range specs {
		ts := ts
		spec := tc.specs[ts.Name]
		needsApproval := spec.RiskLevel == "write"
		safe := spec.RetrySafety == sideeffect.RetrySafetySafe
		out = append(out, pipeline.Tool{
			Name:          spec.Name,
			Description:   spec.Description,
			Parameters:    spec.Parameters,
			Safe:          safe,
			NeedsApproval: needsApproval,
			ResourceKey: func(_ context.Context, rawArgs []byte) (string, error) {
				return resourceKeyFromArgs(routerID, spec.ResourceTag, rawArgs), nil
			},
			Handler: func(ctx context.Context, args []byte) (string, error) {
				meta := ExecMetaFrom(ctx)
				sid := "adhoc"
				caller := "llm_react"
				if meta != nil {
					if meta.SessionID != "" {
						sid = meta.SessionID
					}
					if meta.Caller != "" {
						caller = meta.Caller
					}
				}
				if needsApproval && onProposeWrite != nil {
					return onProposeWrite(ctx, sid, spec.Name, string(args))
				}
				callCtx := WithExecMeta(ctx, &ExecutionContext{
					CallID:    fmt.Sprintf("rt_%s_%s", spec.Name, uuid.NewString()[:8]),
					SessionID: sid,
					RouterID:  routerID,
					Caller:    caller,
				})
				res, _, err := tc.Do(callCtx, invoke.Call{
					Server: routerID,
					Name:   spec.Name,
					Args:   string(args),
					Caller: caller,
				})
				if err != nil {
					return "", err
				}
				return res.Text, nil
			},
		})
	}
	return out
}

func (tc *ToolChain) Spec(name string) (ToolSpecMeta, bool) {
	s, ok := tc.specs[name]
	return s, ok
}

// OrderedToolNames returns registered tool names sorted read-only first, then lexicographically.
func (tc *ToolChain) OrderedToolNames() []string {
	reads := make([]string, 0, len(tc.specs))
	writes := make([]string, 0, len(tc.specs))
	for name, spec := range tc.specs {
		if spec.RiskLevel == "write" {
			writes = append(writes, name)
		} else {
			reads = append(reads, name)
		}
	}
	sort.Strings(reads)
	sort.Strings(writes)
	return append(reads, writes...)
}

// Do executes a tool call through the non-bypassable chain, captures the exact
// invoke.Record (guaranteed exactly one record per invocation), and persists
// it into the durable AIInvocationLog journal.
func (tc *ToolChain) Do(ctx context.Context, call invoke.Call) (invoke.Result, invoke.Record, error) {
	meta := ExecMetaFrom(ctx)
	if meta == nil {
		meta = &ExecutionContext{
			CallID:    "call_" + uuid.NewString()[:12],
			SessionID: "adhoc",
			RouterID:  call.Server,
			Caller:    call.Caller,
		}
		ctx = WithExecMeta(ctx, meta)
	}
	if meta.CallID == "" {
		meta.CallID = "call_" + uuid.NewString()[:12]
	}
	call.Caller = meta.Caller

	callStart := time.Now()
	execCtx := ctx
	if meta != nil && meta.AllowWriteDirect && meta.Caller == "human_confirm" {
		execCtx = WithExecMeta(ctx, meta)
	}
	res, err := tc.chain.Do(execCtx, call)
	captured := invoke.Record{
		Call:     call,
		Allowed:  true,
		Err:      err,
		Duration: time.Since(callStart),
		OutBytes: len(res.Text),
	}
	if err != nil {
		if len(meta.RefusedStages) > 0 {
			captured.Allowed = false
			captured.Stages = append([]invoke.StageResult(nil), meta.RefusedStages...)
		} else {
			var deny *invoke.DenyError
			if stderrors.As(err, &deny) {
				captured.Allowed = false
				captured.Stages = []invoke.StageResult{{Stage: deny.Stage, Allow: false, Reason: deny.Reason}}
			}
		}
	}

	persistInvocationJournal(ctx, tc, meta, call, captured, res)
	return res, captured, err
}

func persistInvocationJournal(ctx context.Context, tc *ToolChain, meta *ExecutionContext, call invoke.Call, rec invoke.Record, res invoke.Result) {
	gdb := db.GetDB()
	if gdb == nil {
		return
	}
	spec := tc.specs[call.Name]
	status := "executed"
	failClass := ""
	retryable := false
	detail := ""

	if rec.Refused() || !rec.Allowed {
		status = "refused"
		detail = logredact.Redact(rec.Err.Error())
		if spec.RiskLevel == "write" && !meta.AllowWriteDirect {
			status = "pending_approval"
		}
	} else if rec.Err != nil {
		status = "failed"
		failClass = string(toolfail.Classify(rec.Err))
		retryable = toolfail.Retryable(rec.Err)
		detail = logredact.Redact(rec.Err.Error())
	} else {
		if len(res.Text) > 200 {
			detail = logredact.Redact(res.Text[:200]) + "..."
		} else {
			detail = logredact.Redact(res.Text)
		}
	}

	stagesBytes, _ := json.Marshal(rec.Stages)
	logRow := &model.AIInvocationLog{
		CallID:                meta.CallID,
		SessionID:             meta.SessionID,
		RouterID:              meta.RouterID,
		Caller:                meta.Caller,
		ToolName:              call.Name,
		RiskLevel:             spec.RiskLevel,
		Allowed:               rec.Allowed,
		Acted:                 rec.Acted(),
		Status:                status,
		FailureClass:          failClass,
		Retryable:             retryable,
		DurationMs:            rec.Duration.Milliseconds(),
		ResultBytes:           rec.OutBytes,
		NeutralizedInjections: meta.NeutralizedInjections,
		StagesJSON:            string(stagesBytes),
		Detail:                detail,
		CreatedAt:             time.Now(),
	}
	if err := gdb.WithContext(ctx).Create(logRow).Error; err != nil {
		logx.Warn("persist AIInvocationLog failed", logx.ErrKey, err, "tool", call.Name)
	}
}
