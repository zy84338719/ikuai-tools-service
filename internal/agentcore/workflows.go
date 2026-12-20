package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/oagentkit/guardx/fence"
	"github.com/oagentkit/guardx/invoke"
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

// WorkflowDef defines a Go-orchestrated diagnostic SOP ("编排是代码，LLM 只做单环节").
type WorkflowDef struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	NeedsTarget bool   `json:"needs_target"`
	TargetHint  string `json:"target_hint,omitempty"`
	Steps       []WorkflowStepDef `json:"steps"`
	SynthesisPrompt string `json:"-"`
}

type WorkflowStepDef struct {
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
					Name: "采集路由器实时负载与连接数", ToolName: "get_overview",
					ArgsJSON: func(string) string { return "{}" },
				},
				{
					Name: "巡检 WAN 链路质量与体检分", ToolName: "get_health_score",
					ArgsJSON: func(string) string { return "{}" },
				},
				{
					Name: "拉取在线终端流量排行", ToolName: "list_online_clients",
					ArgsJSON: func(string) string { return `{"limit":30}` },
				},
				{
					Name: "检查现有端口映射暴露面", ToolName: "list_port_mappings",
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
					Name: "检索在线/离线终端与上下线事件", ToolName: "probe_client",
				},
				{
					Name: "核查终端关联 QoS 限速与 MAC 规则", ToolName: "probe_client_policy",
				},
				{
					Name: "核查定时封禁台账与 WOL 名录", ToolName: "list_wol_devices",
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
					Name: "采集全部 DNAT 端口映射规则", ToolName: "list_port_mappings",
					ArgsJSON: func(string) string { return "{}" },
				},
				{
					Name: "探测 DMZ / ACL / MAC 过滤安全态势", ToolName: "probe_security_posture",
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

// RunWorkflow executes a deterministic SOP pipeline in Go, checkpointing every
// step to SQLite AIWorkflowRun, streaming live step events, and returning the
// fenced evidence bundle + synthesis prompt for the LLM.
func RunWorkflow(
	ctx context.Context,
	wf WorkflowDef,
	routerID, sessionID, target string,
	tc *ToolChain,
	probeFn func(ctx context.Context, routerID, toolName, target string) (string, error),
	emitStep func(WorkflowStepEvent),
) (runID string, evidenceText string, err error) {
	runID = "wfr_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:14]
	start := time.Now()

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

	var evidenceBlocks []string
	stepsLog := make([]map[string]any, 0, len(wf.Steps))
	execMeta := &ExecutionContext{
		CallID:    "wf_" + runID,
		SessionID: sessionID,
		RouterID:  routerID,
		Caller:    "sop_workflow",
	}

	for i, step := range wf.Steps {
		if ctx.Err() != nil {
			finalizeWorkflowRun(runID, "aborted", stepsLog, "", start)
			return runID, "", ctx.Err()
		}
		if i > 0 {
			// Respectful pacing between router probes to avoid triggering iKuai v4 token rate-limits.
			select {
			case <-ctx.Done():
				finalizeWorkflowRun(runID, "aborted", stepsLog, "", start)
				return runID, "", ctx.Err()
			case <-time.After(120 * time.Millisecond):
			}
		}
		if emitStep != nil {
			emitStep(WorkflowStepEvent{
				RunID: runID, WorkflowID: wf.ID, StepIndex: i + 1,
				StepName: step.Name, ToolName: step.ToolName, Status: "running",
			})
		}

		stepStart := time.Now()
		var out string
		var stepErr error

		if step.ArgsJSON != nil {
			callCtx := WithExecMeta(ctx, &ExecutionContext{
				CallID:    fmt.Sprintf("%s_s%d", runID, i+1),
				SessionID: sessionID,
				RouterID:  routerID,
				Caller:    "sop_workflow",
			})
			res, _, callErr := tc.Do(callCtx, invoke.Call{Server: routerID, Name: step.ToolName, Args: step.ArgsJSON(target)})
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

		// Carry forward any prompt-injection neutralizations into step log.
		durMs := time.Since(stepStart).Milliseconds()
		stepStatus := "completed"
		summary := "已完成"
		if stepErr != nil {
			stepStatus = "failed"
			summary = stepErr.Error()
			out = fmt.Sprintf("采集失败: %v", stepErr)
		} else if execMeta.NeutralizedInjections > 0 {
			summary = fmt.Sprintf("已完成（已中和 %d 处注入特征）", execMeta.NeutralizedInjections)
		}

		stepsLog = append(stepsLog, map[string]any{
			"index":       i + 1,
			"name":        step.Name,
			"tool":        step.ToolName,
			"status":      stepStatus,
			"duration_ms": durMs,
			"summary":     summary,
		})
		// Checkpoint progress to SQLite after every step ("续跑而非重放").
		checkpointWorkflowSteps(runID, stepsLog)

		if emitStep != nil {
			emitStep(WorkflowStepEvent{
				RunID: runID, WorkflowID: wf.ID, StepIndex: i + 1,
				StepName: step.Name, ToolName: step.ToolName,
				Status: stepStatus, DurationMs: durMs, Summary: summary,
			})
		}

		fencedBlock, _ := fence.Data(fmt.Sprintf("sop_%s_step_%d_%s", wf.ID, i+1, step.ToolName), out)
		evidenceBlocks = append(evidenceBlocks, fencedBlock)
	}

	evidenceText = fmt.Sprintf("SOP【%s】确定性采集结果（目标路由器：%s，目标参数：%s）：\n\n%s\n\n%s",
		wf.Title, routerID, defaultIfEmpty(target, "无"), strings.Join(evidenceBlocks, "\n\n"), wf.SynthesisPrompt)
	return runID, evidenceText, nil
}

func defaultIfEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}

func checkpointWorkflowSteps(runID string, stepsLog []map[string]any) {
	gdb := db.GetDB()
	if gdb == nil {
		return
	}
	b, _ := json.Marshal(stepsLog)
	_ = gdb.Model(&model.AIWorkflowRun{}).Where("run_id = ?", runID).Update("steps_json", string(b)).Error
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
