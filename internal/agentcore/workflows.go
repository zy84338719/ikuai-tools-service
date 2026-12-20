package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/oagentkit/guardx/fence"
	"github.com/oagentkit/guardx/invoke"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
	"github.com/yi-nology/goagent-kernel/protocol"
	"github.com/yi-nology/goagent-runtime/workflow"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

// WorkflowStepStatus reports live progress of one deterministic SOP step.
type WorkflowStepEvent struct {
	RunID      string `json:"run_id"`
	WorkflowID string `json:"workflow_id"`
	StepIndex  int    `json:"step_index"`
	StepName   string `json:"step_name"`
	ToolName   string `json:"tool_name"`
	Status     string `json:"status"` // running | completed | failed
	DurationMs int64  `json:"duration_ms,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

// WorkflowDef defines a Go-orchestrated diagnostic SOP ("编排是代码，LLM 只做单环节")
// compiled into a real goagent-runtime/workflow.Graph (ScriptNode DAG + AgentNode synthesis).
type WorkflowDef struct {
	ID              string            `json:"id"`
	Title           string            `json:"title"`
	Description     string            `json:"description"`
	NeedsTarget     bool              `json:"needs_target"`
	TargetHint      string            `json:"target_hint,omitempty"`
	Steps           []WorkflowStepDef `json:"steps"`
	SynthesisPrompt string            `json:"-"`
}

type WorkflowStepDef struct {
	ID       string
	Name     string
	ToolName string
	ArgsJSON func(target string) string
	Probe    func(ctx context.Context, routerID, target string) (string, error)
}

// AllWorkflows returns the deterministic diagnostic SOP catalog.
func AllWorkflows() []WorkflowDef {
	return []WorkflowDef{
		{
			ID:          "network_health_sop",
			Title:       "全网健康巡检 SOP",
			Description: "确定性编排 4 步：采集系统负载 → 核查 WAN 链路 RTT/丢包 → 统计在线/离线终端 → 汇总体检分与日志，再由 AI 输出排障结论与整改卡片。",
			NeedsTarget: false,
			Steps: []WorkflowStepDef{
				{
					ID: "overview", Name: "采集路由器实时负载与连接数", ToolName: "get_overview",
					ArgsJSON: func(string) string { return "{}" },
				},
				{
					ID: "health", Name: "巡检 WAN 链路质量与体检分", ToolName: "get_health_score",
					ArgsJSON: func(string) string { return "{}" },
				},
				{
					ID: "clients", Name: "拉取在线终端流量排行", ToolName: "list_online_clients",
					ArgsJSON: func(string) string { return `{"limit":30}` },
				},
				{
					ID: "dnat", Name: "检查现有端口映射暴露面", ToolName: "list_port_mappings",
					ArgsJSON: func(string) string { return "{}" },
				},
			},
			SynthesisPrompt: "请基于以上确定性采集的 4 步巡检证据，输出：\n1. **综合健康评估**（正常 / 关注 / 异常）\n2. **关键指标摘要表**（CPU/内存/温度/连接数/在线终端/WAN 质量）\n3. **发现的风险或瓶颈**（按严重度排序）\n4. **可执行处置建议**（若存在明确风险且需操作路由器，请调用提议工具生成确认卡片）。",
		},
		{
			ID:          "client_troubleshoot_sop",
			Title:       "终端断网与限速排障 SOP",
			Description: "输入终端 IP/MAC/主机名（留空自动锁定当前流量最高终端），确定性关联终端状态、QoS 限速、MAC 过滤与定时封禁台账，快速定位根因。",
			NeedsTarget: true,
			TargetHint:  "输入目标 IP、MAC 或主机名（可选）",
			Steps: []WorkflowStepDef{
				{
					ID: "client", Name: "检索在线/离线终端与上下线事件", ToolName: "probe_client",
				},
				{
					ID: "policy", Name: "核查终端关联 QoS 限速与 MAC 规则", ToolName: "probe_client_policy",
				},
				{
					ID: "wol", Name: "核查定时封禁台账与 WOL 名录", ToolName: "list_wol_devices",
				},
			},
			SynthesisPrompt: "请基于以上终端排障采集结果，给出：\n1. **目标终端画像**（IP/MAC/接口/连接数/速率/最近状态）\n2. **断网或卡顿根因判定**（逐条排查：IP/租约、QoS 限速、MAC 过滤、定时封禁、上游链路）\n3. **恢复建议**（如需解封/唤醒/调整限速，请调用提议工具生成确认卡片）。",
		},
		{
			ID:          "port_security_audit_sop",
			Title:       "端口映射与安全边界审计 SOP",
			Description: "确定性审计托管 DNAT 冲突台账、DMZ 暴露主机、ACL 规则与 MAC 过滤模式，识别高危端口冲突与边界风险。",
			NeedsTarget: false,
			Steps: []WorkflowStepDef{
				{
					ID: "port_mappings", Name: "采集全部 DNAT 端口映射规则", ToolName: "list_port_mappings",
					ArgsJSON: func(string) string { return "{}" },
				},
				{
					ID: "security_posture", Name: "探测 DMZ / ACL / MAC 过滤安全态势", ToolName: "probe_security_posture",
				},
			},
			SynthesisPrompt: "请基于以上端口映射与安全边界数据，输出：\n1. **端口冲突与台账不一致项**\n2. **公网暴露面评估**（DMZ、全端口/高危端口如 22/3389/445/6379、停用规则）\n3. **安全加固建议**（如需新增 ACL 或封禁风险源，请调用提议工具）。",
		},
	}
}

func FindWorkflow(id string) (*WorkflowDef, bool) {
	for _, w := range AllWorkflows() {
		if w.ID == id {
			cp := w
			return &cp, true
		}
	}
	return nil, false
}

// BuildSOPGraph compiles a WorkflowDef into a real goagent-runtime/workflow.Graph
// with deterministic ScriptNode probes (bounded retry + PolicySkip on non-fatal probe errors)
// feeding a downstream AgentNode("synthesis").
func BuildSOPGraph(
	wf WorkflowDef,
	routerID, sessionID, target string,
	tc *ToolChain,
	probeFn func(ctx context.Context, routerID, toolName, target string) (string, error),
	onStepDone func(idx int, step WorkflowStepDef, out string, durMs int64, err error),
	synthesisFn workflow.AgentFunc,
) (*workflow.Graph, error) {
	nodes := make([]workflow.Node, 0, len(wf.Steps)+1)
	stepIDs := make([]string, 0, len(wf.Steps))
	for i, step := range wf.Steps {
		idx := i
		step := step
		nodeID := step.ID
		if nodeID == "" {
			nodeID = fmt.Sprintf("step_%d", idx+1)
		}
		stepIDs = append(stepIDs, nodeID)
		stepExecutor := func(ctx context.Context, _ workflow.Input) (workflow.Values, error) {
			if idx > 0 {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(100 * time.Millisecond):
				}
			}
			stepStart := time.Now()
			var out string
			var stepErr error
			if step.ArgsJSON != nil && tc != nil {
				callCtx := WithExecMeta(ctx, &ExecutionContext{
					CallID:    fmt.Sprintf("sop_%s_%s_%s", wf.ID, nodeID, uuid.NewString()[:6]),
					SessionID: sessionID,
					RouterID:  routerID,
					Caller:    "sop_workflow",
				})
				res, _, callErr := tc.Do(callCtx, invoke.Call{
					Server: routerID,
					Name:   step.ToolName,
					Args:   step.ArgsJSON(target),
					Caller: "sop_workflow",
				})
				if callErr != nil {
					stepErr = callErr
				} else {
					out = res.Text
				}
			} else if step.Probe != nil {
				out, stepErr = step.Probe(ctx, routerID, target)
			} else if probeFn != nil {
				out, stepErr = probeFn(ctx, routerID, step.ToolName, target)
			}

			durMs := time.Since(stepStart).Milliseconds()
			if onStepDone != nil {
				onStepDone(idx, step, out, durMs, stepErr)
			}
			if stepErr != nil {
				return workflow.Values{
					"evidence": workflow.String(fmt.Sprintf("采集失败: %v", stepErr)),
					"ok":       workflow.Bool(false),
				}, stepErr
			}
			return workflow.Values{
				"evidence": workflow.String(out),
				"ok":       workflow.Bool(true),
			}, nil
		}
		nodes = append(nodes, workflow.ScriptNode(
			nodeID,
			stepExecutor,
			workflow.WithLabel(step.Name),
			workflow.WithMaxAttempts(2),
			workflow.WithErrorPolicy(workflow.PolicySkip),
		))
	}

	if synthesisFn == nil {
		synthesisFn = func(_ context.Context, prompt string) (string, error) {
			return prompt, nil
		}
	}
	promptFn := func(_ context.Context, in workflow.Input) (string, error) {
		return FormatSOPEvidenceFromMap(wf, routerID, target, map[string]workflow.Values{
			"__merged__": in.Values,
		}), nil
	}
	stepInputs := make(map[string]workflow.Binding, len(stepIDs))
	for _, id := range stepIDs {
		stepInputs[id] = workflow.BindOptional(id, "evidence")
	}
	nodes = append(nodes, workflow.AgentNode(
		"synthesis",
		promptFn,
		synthesisFn,
		workflow.WithDependsOn(stepIDs...),
		workflow.WithInputs(stepInputs),
		workflow.WithLabel("AI 诊断综合报告"),
	))
	return workflow.NewGraph(nodes...)
}

// FormatSOPEvidenceFromMap builds the fenced evidence prompt from upstream workflow node outputs.
func FormatSOPEvidenceFromMap(wf WorkflowDef, routerID, target string, outputs map[string]workflow.Values) string {
	blocks := make([]string, 0, len(wf.Steps))
	merged := outputs["__merged__"]
	for i, step := range wf.Steps {
		nodeID := step.ID
		if nodeID == "" {
			nodeID = fmt.Sprintf("step_%d", i+1)
		}
		raw := "step skipped"
		if nv, ok := outputs[nodeID]; ok {
			if v, ok2 := nv["evidence"]; ok2 {
				if s, err := v.AsString(); err == nil && s != "" {
					raw = s
				}
			}
		} else if v, ok := merged[nodeID]; ok {
			if s, err := v.AsString(); err == nil && s != "" {
				raw = s
			}
		} else if v, ok := merged[nodeID+".evidence"]; ok {
			if s, err := v.AsString(); err == nil && s != "" {
				raw = s
			}
		}
		fencedBlock, _ := fence.Data(fmt.Sprintf("sop_%s_step_%d_%s", wf.ID, i+1, step.ToolName), raw)
		blocks = append(blocks, fencedBlock)
	}
	return fmt.Sprintf("SOP【%s (%s)】确定性采集结果（目标路由器：%s，目标参数：%s）：\n\n%s\n\n%s",
		wf.Title, wf.ID, routerID, defaultIfEmpty(target, "无"), strings.Join(blocks, "\n\n"), wf.SynthesisPrompt)
}

// RunWorkflow executes a deterministic SOP DAG via goagent-runtime/workflow
// (checkpointed into WorkflowFacade, ownership-serialized via RunOwner,
// streamed live via eventbus subscription, and summarized into AIWorkflowRun).
func RunWorkflow(
	ctx context.Context,
	engine *AgentEngine,
	wf WorkflowDef,
	routerID, sessionID, target string,
	probeFn func(ctx context.Context, routerID, toolName, target string) (string, error),
	emitStep func(WorkflowStepEvent),
) (runID string, evidenceText string, finalText string, err error) {
	runID = "wfr_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:14]
	start := time.Now()

	if engine == nil || engine.Workflow() == nil {
		return runID, "", "", fmt.Errorf("agent workflow runtime not initialized")
	}

	runRow := &model.AIWorkflowRun{
		RunID:         runID,
		WorkflowID:    wf.ID,
		WorkflowTitle: wf.Title,
		RouterID:      routerID,
		Target:        strings.TrimSpace(target),
		Status:        "running",
		CreatedAt:     start,
	}
	if gdb := db.GetDB(); gdb != nil {
		_ = gdb.WithContext(ctx).Create(runRow).Error
	}

	var (
		mu       sync.Mutex
		stepsLog = make([]map[string]any, 0, len(wf.Steps))
		startMap = map[string]time.Time{}
	)

	stepByNodeID := func(nodeID string) (int, WorkflowStepDef, bool) {
		for i, s := range wf.Steps {
			id := s.ID
			if id == "" {
				id = fmt.Sprintf("step_%d", i+1)
			}
			if id == nodeID {
				return i, s, true
			}
		}
		return -1, WorkflowStepDef{}, false
	}

	bus := engine.Workflow().Bus()
	subCtx, cancelSub := context.WithCancel(context.Background())
	eventsCh, unsub := bus.Subscribe(subCtx)
	subDone := make(chan struct{})
	async.GoSafe(func() {
		defer close(subDone)
		for ev := range eventsCh {
			if ev.SessionID != runID || emitStep == nil {
				continue
			}
			nodeID, _ := ev.Payload["node_id"].(string)
			if nodeID == "" || nodeID == "synthesis" {
				continue
			}
			idx, stepDef, ok := stepByNodeID(nodeID)
			if !ok {
				continue
			}
			switch ev.Type {
			case workflow.EventStepStarted:
				mu.Lock()
				startMap[nodeID] = time.Now()
				mu.Unlock()
				emitStep(WorkflowStepEvent{
					RunID: runID, WorkflowID: wf.ID, StepIndex: idx + 1,
					StepName: stepDef.Name, ToolName: stepDef.ToolName, Status: "running",
				})
			case workflow.EventStepFinished:
				stStr, _ := ev.Payload["status"].(string)
				errMsg, _ := ev.Payload["error"].(string)
				mu.Lock()
				t0 := startMap[nodeID]
				mu.Unlock()
				durMs := time.Since(t0).Milliseconds()
				uiStatus := "completed"
				summary := "已完成"
				if stStr == "failed" {
					uiStatus = "failed"
					summary = errMsg
				}
				emitStep(WorkflowStepEvent{
					RunID: runID, WorkflowID: wf.ID, StepIndex: idx + 1,
					StepName: stepDef.Name, ToolName: stepDef.ToolName,
					Status: uiStatus, DurationMs: durMs, Summary: summary,
				})
			}
		}
	})
	defer func() {
		unsub()
		cancelSub()
		<-subDone
	}()

	graph, err := BuildSOPGraph(
		wf, routerID, sessionID, strings.TrimSpace(target), engine.ToolChain(), probeFn,
		func(idx int, step WorkflowStepDef, _ string, durMs int64, stepErr error) {
			st := "completed"
			sum := "已完成"
			if stepErr != nil {
				st = "failed"
				sum = stepErr.Error()
			}
			mu.Lock()
			stepsLog = append(stepsLog, map[string]any{
				"index": idx + 1, "name": step.Name, "tool": step.ToolName,
				"status": st, "duration_ms": durMs, "summary": sum,
			})
			b, _ := json.Marshal(stepsLog)
			mu.Unlock()
			if gdb := db.GetDB(); gdb != nil {
				_ = gdb.WithContext(ctx).Model(&model.AIWorkflowRun{}).Where("run_id = ?", runID).Update("steps_json", string(b)).Error
			}
		},
		func(_ context.Context, prompt string) (string, error) {
			evidenceText = prompt
			return prompt, nil
		},
	)
	if err != nil {
		finalizeWorkflowRun(runID, "failed", stepsLog, "", start)
		return runID, "", "", err
	}

	app, err := engine.Workflow().Bind(graph)
	if err != nil {
		finalizeWorkflowRun(runID, "failed", stepsLog, "", start)
		return runID, "", "", err
	}

	verRef := app.Engine().VersionRef()
	res, runErr := app.Run(ctx, runID, workflow.Values{
		"router_id": workflow.String(routerID),
		"target":    workflow.String(strings.TrimSpace(target)),
	})
	if runErr != nil {
		finalizeWorkflowRun(runID, "aborted", stepsLog, "", start)
		return runID, "", "", runErr
	}
	if v, ok := res.Output("synthesis", "final"); ok {
		if s, sErr := v.AsString(); sErr == nil {
			finalText = s
		}
	}
	if evidenceText == "" {
		evidenceText = FormatSOPEvidenceFromMap(wf, routerID, strings.TrimSpace(target), res.Outputs)
	}
	logx.Info("sop workflow completed",
		"run_id", runID, "workflow", wf.ID, "version_digest", verRef.Digest, "status", res.Status)
	return runID, evidenceText, finalText, nil
}

// ParseDiagnosticReport parses an untrusted LLM diagnostic JSON response using
// goagent-kernel/protocol.ParseLLMReport (5-level fault-tolerant extraction + engine
// field stripping + ordinal confidence clamping) and validates evidence references.
func ParseDiagnosticReport(raw string) (*protocol.Report, []string, error) {
	rep, err := protocol.ParseLLMReport(raw)
	if err != nil {
		return nil, nil, err
	}
	protocol.AssignEvidenceIDs(rep)
	warnings := protocol.CheckEvidenceRefs(rep)
	return rep, warnings, nil
}

func defaultIfEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}

func finalizeWorkflowRun(runID, status string, stepsLog []map[string]any, summaryMD string, start time.Time) {
	gdb := db.GetDB()
	if gdb == nil {
		return
	}
	now := time.Now()
	b, _ := json.Marshal(stepsLog)
	_ = gdb.Model(&model.AIWorkflowRun{}).Where("run_id = ?", runID).Updates(map[string]any{
		"status":      status,
		"steps_json":  string(b),
		"summary_md":  summaryMD,
		"duration_ms": time.Since(start).Milliseconds(),
		"finished_at": &now,
	}).Error
}
