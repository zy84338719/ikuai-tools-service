package agentcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	stderrors "errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/oagentkit/agent/roundguard"
	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/guardx/toolfail"
	"github.com/oagentkit/promptx/steering"
	"github.com/oagentkit/textx/budget"
	"github.com/oagentkit/textx/compact"
	"github.com/oekit/logx"
	"github.com/yi-nology/goagent-kernel/controlplane"
	"github.com/yi-nology/goagent-kernel/eventbus"
	"github.com/yi-nology/goagent-kernel/watchdog"
	"github.com/yi-nology/goagent-runtime/agentloop"
	"github.com/yi-nology/goagent-runtime/chat"
	"github.com/yi-nology/goagent-runtime/control"
	"github.com/yi-nology/goagent-runtime/observe"
	"github.com/yi-nology/goagent-runtime/pipeline"
	rt "github.com/yi-nology/goagent-runtime/runtime"
	"github.com/yi-nology/goagent-runtime/trace"
)

// EngineOptions configures the goagent-runtime backed AgentEngine.
type EngineOptions struct {
	RuntimeSQLitePath  string // empty => in-memory embedded runtime (tests)
	WorkflowSQLitePath string // empty => in-memory workflow facade (tests)
	ControlFilePath    string // empty => in-memory control store (tests)
	Model              chat.Model
	ToolExecutor       func(ctx context.Context, routerID string, name string, argsJSON string) (string, error)
}

type noopChatModel struct{}

func (noopChatModel) Chat(_ context.Context, _ chat.ChatRequest) (chat.ChatResponse, error) {
	return chat.ChatResponse{Content: "ok"}, nil
}

// ReActEvent carries structured live events emitted during a ReAct/SOP turn.
type ReActEvent struct {
	Type    string         // delta | model_info | tool_call | tool_result | action | roundguard | done
	Payload map[string]any `json:"payload"`
}

// ReActRequest configures a single multi-turn ReAct execution governed by
// goagent-runtime, oagentkit/agent/roundguard, oagentkit/textx/budget+compact,
// goagent-kernel/watchdog, and goagent-runtime/trace.
type ReActRequest struct {
	SessionID    string
	RouterID     string
	Caller       string // "llm_react" | "sop_workflow"
	SystemBlocks []string
	History      []chat.Message
	Tools        []chat.ToolSpec
	ExecuteRead  func(ctx context.Context, tc chat.ToolCall) (string, time.Duration, int, error)
	ProposeWrite func(ctx context.Context, tc chat.ToolCall) (actionID, title, idemKey string, err error)
	Emit         func(ev ReActEvent)
}

// ReActOutcome summarizes the completed ReAct loop with full telemetry.
type ReActOutcome struct {
	RunID          string      `json:"run_id"`
	FinalText      string      `json:"final_text"`
	Rounds         int         `json:"rounds"`
	ToolCalls      int         `json:"tool_calls"`
	StopReason     string      `json:"stop_reason"`
	StopIsFailure  bool        `json:"stop_is_failure"`
	ForcedFinal    bool        `json:"forced_final"`
	BudgetPressure string      `json:"budget_pressure"`
	ContextTokens  int         `json:"context_tokens"`
	Usage          *chat.Usage `json:"usage,omitempty"`
}

// AgentEngine is the unified runtime assembly powered by:
//   - goagent-runtime/runtime (SQLite WAL checkpoint & durable sessions)
//   - goagent-runtime/workflow (deterministic SOP DAGs + RunOwner)
//   - goagent-runtime/trace (Session → Run → Turn → ToolCall / Step → Attempt projection)
//   - goagent-runtime/control (Pause / Resume / Cancel / Steer / Enqueue)
//   - goagent-kernel/watchdog (tool-call pairing invariant monitoring over eventbus)
//   - goagent-kernel/protocol (5-level fault-tolerant diagnostic report parsing)
//   - oagentkit/agent/roundguard (pre-call budgets + 5-shape no-progress detection)
//   - oagentkit/textx/budget + compact (context window pressure + repair + microcompact)
//   - oagentkit/promptx/steering (ForceFinalPrompt + runtime steering queue)
type AgentEngine struct {
	effectStore *EffectStore
	toolChain   *ToolChain
	runtime     *rt.Runtime
	workflow    *rt.Workflow
	trace       *trace.Collector
	control     *control.Controller
	bus         *eventbus.Bus
	watchCancel context.CancelFunc
	unsubs      []func()
	closeOnce   sync.Once
}

func NewAgentEngine(opts EngineOptions) (*AgentEngine, error) {
	effStore := NewEffectStore(nil)
	execFn := opts.ToolExecutor
	if execFn == nil {
		execFn = func(_ context.Context, _ string, name string, _ string) (string, error) {
			return "", fmt.Errorf("tool executor not wired: %s", name)
		}
	}
	tc, err := NewToolChain(nil, execFn)
	if err != nil {
		return nil, err
	}

	collector := trace.NewCollector()
	bus := eventbus.New()
	unsubs := []func(){
		observe.Attach(context.Background(), bus, collector.Sink()),
		observe.Attach(context.Background(), bus, observe.RedactSink(func(ev eventbus.Event) {
			if ev.Level == "error" || ev.Level == "warn" {
				logx.Warn("agent event", "type", ev.Type, "session", ev.SessionID, "case", ev.CaseID)
			}
		}, logredact.Redact)),
	}

	var ctrlStore control.Store
	if strings.TrimSpace(opts.ControlFilePath) != "" {
		fs, ferr := control.OpenFile(opts.ControlFilePath)
		if ferr != nil {
			return nil, fmt.Errorf("open agent control file store: %w", ferr)
		}
		ctrlStore = fs
	} else {
		ctrlStore = control.NewMemStore()
	}
	ctrl, err := control.New(ctrlStore)
	if err != nil {
		return nil, fmt.Errorf("init agent controller: %w", err)
	}

	// Run goagent-kernel/watchdog over eventbus to catch any tool_call/tool_result pairing drift.
	wdg := watchdog.New(func(sessionID, caseID string, stepID *uint64, typ, level string, payload map[string]any) {
		logx.Warn("agent watchdog pairing violation", "session_id", sessionID, "case_id", caseID, "type", typ, "payload", payload)
	})
	wdgCtx, wdgCancel := context.WithCancel(context.Background())
	go wdg.Run(wdgCtx, bus)

	modelFace := opts.Model
	if modelFace == nil {
		modelFace = noopChatModel{}
	}
	defaultApprovalGate := func(_ context.Context, _ string, _ chat.ToolCall) (agentloop.Approval, error) {
		return agentloop.ApprovalSuspend, nil
	}

	// Assemble goagent-runtime/runtime template (Standalone SQLite WAL or Embedded in-memory).
	var rtInstance *rt.Runtime
	var wfFacade *rt.Workflow
	if strings.TrimSpace(opts.RuntimeSQLitePath) != "" {
		rtInstance, err = rt.NewStandalone(rt.Config{
			Model:           modelFace,
			Tools:           tc.RuntimeTools("default", nil),
			Observer:        collector.Sink(),
			ApprovalGate:    defaultApprovalGate,
			Controller:      ctrl,
			Executor:        "ikuai-tools-service",
			OutputValidator: validateNonEmptyOutput,
		}, opts.RuntimeSQLitePath)
		if err != nil {
			wdgCancel()
			return nil, fmt.Errorf("init standalone agent runtime: %w", err)
		}
		wfFacade, err = rt.NewWorkflow(rt.WorkflowConfig{
			Backend:  rt.WorkflowSQLite(opts.WorkflowSQLitePath),
			Observer: collector.Sink(),
		})
		if err != nil {
			wdgCancel()
			_ = rtInstance.Close()
			return nil, fmt.Errorf("init sqlite workflow facade: %w", err)
		}
	} else {
		rtInstance, err = rt.NewEmbedded(rt.Config{
			Model:        modelFace,
			Tools:        tc.RuntimeTools("default", nil),
			Observer:     collector.Sink(),
			ApprovalGate: defaultApprovalGate,
			Controller:   ctrl,
			Executor:     "ikuai-tools-service",
		})
		if err != nil {
			wdgCancel()
			return nil, fmt.Errorf("init embedded agent runtime: %w", err)
		}
		wfFacade, err = rt.NewWorkflow(rt.WorkflowConfig{
			Backend:  rt.WorkflowMemory(),
			Observer: collector.Sink(),
		})
		if err != nil {
			wdgCancel()
			_ = rtInstance.Close()
			return nil, fmt.Errorf("init memory workflow facade: %w", err)
		}
	}

	return &AgentEngine{
		effectStore: effStore,
		toolChain:   tc,
		runtime:     rtInstance,
		workflow:    wfFacade,
		trace:       collector,
		control:     ctrl,
		bus:         bus,
		watchCancel: wdgCancel,
		unsubs:      unsubs,
	}, nil
}

func validateNonEmptyOutput(_ context.Context, content string) error {
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("model produced empty final answer")
	}
	return nil
}

func (e *AgentEngine) Close() error {
	var err error
	e.closeOnce.Do(func() {
		if e.watchCancel != nil {
			e.watchCancel()
		}
		for _, fn := range e.unsubs {
			fn()
		}
		if e.workflow != nil {
			_ = e.workflow.Close()
		}
		if e.runtime != nil {
			err = e.runtime.Close()
		}
	})
	return err
}

func (e *AgentEngine) ToolChain() *ToolChain        { return e.toolChain }
func (e *AgentEngine) Workflow() *rt.Workflow       { return e.workflow }
func (e *AgentEngine) Runtime() *rt.Runtime         { return e.runtime }
func (e *AgentEngine) Trace() *trace.Collector      { return e.trace }
func (e *AgentEngine) Control() *control.Controller { return e.control }
func (e *AgentEngine) Bus() *eventbus.Bus           { return e.bus }

// Steer enqueues an in-flight user steering message for an active chat session
// via goagent-runtime/control.
func (e *AgentEngine) Steer(ctx context.Context, sessionID, commandID, content string) error {
	if e == nil || e.control == nil {
		return control.ErrNotFound
	}
	epoch := uint64(1)
	if st, err := e.control.State(ctx, sessionID); err == nil && st.Epoch > 0 {
		epoch = st.Epoch
	} else if err != nil && !stderrors.Is(err, control.ErrNotFound) {
		return err
	}
	_, err := e.control.Submit(ctx, control.Request{
		Command: controlplane.Command{
			ID: commandID,
			Type: controlplane.CommandType(control.KindSteer),
			Target: controlplane.CommandTarget{
				RunID: sessionID,
			},
			ExpectedGeneration: epoch,
			Operator:           "user",
			Basis:              "runtime_steer",
		},
		Content: content,
	}, control.SubmitOptions{})
	return err
}

// TraceSnapshot returns the hierarchical goagent-runtime/trace projection for a session
// along with the 9-question Answer for the latest (or specified) runID.
func (e *AgentEngine) TraceSnapshot(sessionID, runID string) map[string]any {
	if e == nil || e.trace == nil {
		return map[string]any{"session_id": sessionID, "runs": []any{}}
	}
	sess, ok := e.trace.Session(sessionID)
	if !ok {
		return map[string]any{"session_id": sessionID, "runs": []any{}}
	}
	if runID == "" && len(sess.Runs) > 0 {
		runID = sess.Runs[len(sess.Runs)-1].RunID
	}
	var ans any
	if runID != "" {
		if a, found := e.trace.Answer(sessionID, runID); found {
			ans = a
		}
	}
	slowest, _ := e.trace.SlowestToolCall(sessionID)
	termFail, _ := e.trace.TerminalFailure(sessionID)
	pauseCall, _ := e.trace.PauseReason(sessionID)
	return map[string]any{
		"session":          sess,
		"answer":           ans,
		"run_count":        e.trace.RunCount(sessionID),
		"usage_summary":    e.trace.UsageSummary(sessionID),
		"slowest_tool":     slowest,
		"terminal_failure": termFail,
		"pending_call_id":  pauseCall,
	}
}

// ReActBudget returns the default pre-call roundguard budget for router troubleshooting.
func ReActBudget() roundguard.Budget {
	return roundguard.Budget{
		MaxRounds:    5,
		MaxToolCalls: 10,
		MaxPerTool: map[string]int{
			"reconnect_wan":       1,
			"block_client":        3,
			"unblock_client":      3,
			"create_port_mapping": 2,
			"wake_wol":            3,
			"kick_client":         3,
		},
		Policy: roundguard.PolicyForceFinal,
	}
}

// PrepareContextMessages applies oagentkit/textx/compact (RepairInterrupted + MaybeMicrocompact)
// and measures context pressure via oagentkit/textx/budget.
func PrepareContextMessages(msgs []chat.Message, windowTokens int) ([]chat.Message, budget.Pressure, int, compact.MicroResult) {
	if windowTokens <= 0 {
		windowTokens = 32000
	}
	cMsgs := toCompactMsgs(msgs)
	cleaned := compact.RepairInterrupted(cMsgs)
	est := compact.EstimateTokens(cleaned)
	pressure := budget.Classify(est, windowTokens)
	micro := compact.MaybeMicrocompact(cleaned, compact.MicroConfig{
		KeepRecent: 2,
	}, time.Time{}, time.Now())
	out := msgs
	if len(cleaned) != len(cMsgs) {
		out = fromCompactMsgs(cleaned)
	}
	if len(micro.ClearedIDs) > 0 || micro.TokensSaved > 0 {
		out = fromCompactMsgs(micro.Messages)
	}
	return out, pressure, est, micro
}

func toCompactMsgs(in []chat.Message) []compact.Message {
	out := make([]compact.Message, 0, len(in))
	for _, m := range in {
		var tcs []compact.ToolCall
		for _, tc := range m.ToolCalls {
			tcs = append(tcs, compact.ToolCall{ID: tc.ID, Name: tc.Name})
		}
		out = append(out, compact.Message{
			Role:       string(m.Role),
			Text:       m.Content,
			ToolCalls:  tcs,
			ToolCallID: m.ToolCallID,
		})
	}
	return out
}

func fromCompactMsgs(in []compact.Message) []chat.Message {
	out := make([]chat.Message, 0, len(in))
	for _, m := range in {
		out = append(out, chat.Message{
			Role:       m.Role,
			Content:    m.Text,
			ToolCallID: m.ToolCallID,
		})
	}
	return out
}

// RunReActLoop executes a bounded, observable, watchdog-paired ReAct loop governed by:
//   - goagent-runtime/chat.Model (streaming + multi-model fallback)
//   - oagentkit/agent/roundguard (pre-call budget checks + 5-shape no-progress detection)
//   - oagentkit/textx/budget + compact (context repair & microcompaction)
//   - oagentkit/promptx/steering (ForceFinalPrompt + control-plane steering)
//   - goagent-kernel/watchdog (tool-call pairing invariant verification over eventbus)
//   - goagent-runtime/trace (Session → Run → Turn → ToolCall hierarchical trace)
func (e *AgentEngine) RunReActLoop(ctx context.Context, model chat.Model, req ReActRequest) (*ReActOutcome, error) {
	if model == nil {
		return nil, fmt.Errorf("chat model is nil")
	}
	runID := fmt.Sprintf("run_%s_%d", strings.TrimPrefix(req.SessionID, "chat_"), time.Now().UnixMilli()%1_000_000)
	emit := func(typ string, payload map[string]any) {
		if req.Emit != nil {
			req.Emit(ReActEvent{Type: typ, Payload: payload})
		}
	}

	publishBus := func(typ string, payload map[string]any) {
		if payload == nil {
			payload = map[string]any{}
		}
		payload["run_id"] = runID
		payload["executor"] = "ikuai-tools-service"
		if e.bus != nil {
			e.bus.Broadcast(eventbus.Event{
				SessionID:  req.SessionID,
				Type:       typ,
				Level:      "info",
				Payload:    payload,
				OccurredAt: time.Now(),
			})
		}
	}
	publishBus("agent.round_start", map[string]any{"round": 1, "caller": req.Caller})

	bud := ReActBudget()
	if err := bud.Validate(); err != nil {
		return nil, fmt.Errorf("invalid roundguard budget: %w", err)
	}
	meter := roundguard.NewMeter()
	rgCfg := roundguard.Config{Window: roundguard.DefaultWindow}

	sysBlocks := append([]string(nil), req.SystemBlocks...)
	history, pressure, estTokens, _ := PrepareContextMessages(req.History, 32000)

	// Drain any queued user steering instructions from control plane.
	if e.control != nil {
		if state, err := e.control.State(ctx, req.SessionID); err == nil {
			var acked []string
			for _, qItem := range state.Queue {
				history = append(history, chat.Message{Role: chat.RoleUser, Content: qItem.Content})
				acked = append(acked, qItem.ID)
			}
			if len(acked) > 0 {
				_ = e.control.Ack(ctx, req.SessionID, acked)
			}
		}
	}

	out := &ReActOutcome{
		RunID:          runID,
		BudgetPressure: pressure.String(),
		ContextTokens:  estTokens,
	}
	var roundObs []roundguard.Observation

	forcedFinalMode := false
	for round := 1; round <= bud.MaxRounds+1; round++ {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}

		// 1. Pre-call budget check (MUST happen before spending tokens).
		if !forcedFinalMode {
			if rdCheck := roundguard.CheckRounds(bud, meter.Used()); !rdCheck.Allowed {
				if bud.EffectivePolicy() == roundguard.PolicyForceFinal {
					forcedFinalMode = true
					history = append(history, chat.Message{Role: chat.RoleUser, Content: steering.ForceFinalPrompt})
					emit("roundguard", map[string]any{"reason": string(roundguard.ReasonForcedFinal), "round": round})
				} else {
					out.StopReason = string(roundguard.ReasonBudgetExhausted)
					out.StopIsFailure = true
					break
				}
			}
		}

		toolsThisRound := req.Tools
		if forcedFinalMode {
			toolsThisRound = nil
		}

		turnMsgs := make([]chat.Message, 0, len(history)+1)
		if len(sysBlocks) > 0 {
			turnMsgs = append(turnMsgs, chat.Message{
				Role:    chat.RoleSystem,
				Content: strings.Join(sysBlocks, "\n\n"),
			})
		}
		turnMsgs = append(turnMsgs, history...)

		resp, err := model.Chat(ctx, chat.ChatRequest{
			Messages: turnMsgs,
			Tools:    toolsThisRound,
			OnDelta: func(d chat.Delta) {
				if d.Kind == chat.DeltaKindText && d.Text != "" {
					emit("delta", map[string]any{"delta": d.Text})
				}
			},
		})
		if err != nil {
			publishBus("agent.session_status", map[string]any{"status": "failed", "error": logredact.Redact(err.Error())})
			return out, err
		}
		meter.Round()
		out.Rounds++
		if resp.Usage != nil {
			out.Usage = resp.Usage
			publishBus("agent.round_end", map[string]any{
				"round":             round,
				"prompt_tokens":     resp.Usage.PromptTokens,
				"completion_tokens": resp.Usage.CompletionTokens,
				"total_tokens":      resp.Usage.TotalTokens,
			})
		}

		if len(resp.ToolCalls) == 0 || forcedFinalMode {
			break
		}

		history = append(history, chat.Message{
			Role:      chat.RoleAssistant,
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})

		toolResults := make([]chat.Message, 0, len(resp.ToolCalls))
		roundFailed := false
		for _, tc := range resp.ToolCalls {
			out.ToolCalls++
			publishBus("agent.tool_call", map[string]any{"call_id": tc.ID, "tool": tc.Name})
			emit("tool_call", map[string]any{
				"id":         tc.ID,
				"name":       tc.Name,
				"risk_level": "read",
				"status":     "running",
			})

			var obsText string
			var execErr error
			var dur time.Duration
			var neutralized int

			// Check total tool calls and per-tool budget BEFORE executing.
			if totCheck := roundguard.CheckToolCalls(bud, meter.Used()); !totCheck.Allowed {
				obsText = toolfail.Observation(toolfail.NotAppliedBudgetDenied)
				emit("tool_result", map[string]any{"id": tc.ID, "name": tc.Name, "ok": false, "failure_class": "budget_denied", "summary": obsText})
			} else if perCheck := roundguard.CheckTool(bud, meter.Used(), tc.Name); !perCheck.Allowed {
				obsText = toolfail.Observation(toolfail.NotAppliedBudgetDenied)
				emit("tool_result", map[string]any{"id": tc.ID, "name": tc.Name, "ok": false, "failure_class": "budget_denied", "summary": obsText})
			} else {
				meter.Tool(tc.Name)
				spec, isKnown := e.toolChain.Spec(tc.Name)
				isWrite := isKnown && spec.RiskLevel == "write"
				if isWrite {
					if req.ProposeWrite == nil {
						obsText = "写操作提议服务未装配"
						execErr = fmt.Errorf("propose write handler not configured")
					} else {
						actID, title, idemKey, pErr := req.ProposeWrite(ctx, tc)
						if pErr != nil {
							obsText = "工具参数校验失败: " + pErr.Error()
							emit("tool_result", map[string]any{"id": tc.ID, "name": tc.Name, "ok": false, "failure_class": "invalid_argument", "summary": obsText})
						} else {
							emit("action", map[string]any{"id": actID, "title": title, "idempotency_key": idemKey})
							obsText = fmt.Sprintf("已生成持久化待用户确认卡片（%s: %s，幂等键 %s），尚未执行。请提醒用户核对并点击卡片上的「确认执行」按钮。", actID, title, idemKey)
						}
					}
				} else if req.ExecuteRead != nil {
					callCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
					callCtx = WithExecMeta(callCtx, &ExecutionContext{
						CallID:    tc.ID,
						SessionID: req.SessionID,
						RouterID:  req.RouterID,
						Caller:    req.Caller,
					})
					obsText, dur, neutralized, execErr = req.ExecuteRead(callCtx, tc)
					cancel()
					if execErr != nil {
						failClass := string(toolfail.Classify(execErr))
						retryable := toolfail.Retryable(execErr)
						obsText = fmt.Sprintf("执行失败 [%s]: %s", failClass, execErr.Error())
						emit("tool_result", map[string]any{
							"id":                     tc.ID,
							"name":                   tc.Name,
							"ok":                     false,
							"duration_ms":            dur.Milliseconds(),
							"failure_class":          failClass,
							"retryable":              retryable,
							"neutralized_injections": neutralized,
							"summary":                execErr.Error(),
						})
					} else {
						emit("tool_result", map[string]any{
							"id":                     tc.ID,
							"name":                   tc.Name,
							"ok":                     true,
							"duration_ms":            dur.Milliseconds(),
							"neutralized_injections": neutralized,
							"summary":                fmt.Sprintf("已完成 (%dms, %dB)", dur.Milliseconds(), len(obsText)),
						})
					}
				}
			}

			publishBus("agent.tool_result", map[string]any{"call_id": tc.ID, "tool": tc.Name, "ok": execErr == nil})
			toolResults = append(toolResults, chat.Message{
				Role:       string(chat.RoleTool),
				ToolCallID: tc.ID,
				Content:    obsText,
			})
			if execErr != nil {
				roundFailed = true
			}
		}
		history = append(history, toolResults...)

		fpParts := make([]string, 0, len(resp.ToolCalls))
		for _, tc := range resp.ToolCalls {
			fpParts = append(fpParts, fingerprintToolCall(tc.Name, tc.Arguments))
		}
		roundObs = append(roundObs, roundguard.Observation{
			Fingerprint: strings.Join(fpParts, "|"),
			Tools:       len(resp.ToolCalls),
			Failed:      roundFailed,
		})

		rgDecision := roundguard.Decide(roundguard.Snapshot{
			Outcome: roundguard.Outcome{ToolCalls: len(resp.ToolCalls)},
			Used:    meter.Used(),
			Obs:     roundObs,
		}, bud, rgCfg)
		if rgDecision.Warn {
			history = append(history, chat.Message{
				Role:    string(chat.RoleUser),
				Content: fmt.Sprintf("回合守卫提示（形态 %s）：请勿重复相同调用，结合已采集结果推进下一步或给出结论。", rgDecision.Shape),
			})
			emit("roundguard", map[string]any{"warn": true, "shape": string(rgDecision.Shape), "round": round})
		}
		if !rgDecision.Continue {
			if rgDecision.Reason.IsFailure() {
				out.StopReason = string(rgDecision.Reason)
				out.StopIsFailure = true
				break
			}
			out.StopReason = string(rgDecision.Reason)
			if rgDecision.Reason == roundguard.ReasonForcedFinal {
				forcedFinalMode = true
				out.ForcedFinal = true
				history = append(history, chat.Message{Role: string(chat.RoleUser), Content: steering.ForceFinalPrompt})
				emit("roundguard", map[string]any{"reason": string(rgDecision.Reason), "round": round})
				continue
			}
			break
		}

		// Re-measure context pressure before next round.
		var p2 budget.Pressure
		history, p2, estTokens, _ = PrepareContextMessages(history, 32000)
		out.BudgetPressure = p2.String()
		out.ContextTokens = estTokens
	}

	publishBus("agent.session_status", map[string]any{
		"status": "succeeded",
		"rounds": out.Rounds,
		"tools":  out.ToolCalls,
	})
	return out, nil
}

func fingerprintToolCall(name, args string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(name) + ":" + strings.TrimSpace(args)))
	return hex.EncodeToString(h[:8])
}

// Keep pipeline imported for explicit package-level contract reference.
var _ = pipeline.KindApplied
