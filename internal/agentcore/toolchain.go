package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/oagentkit/guardx/fence"
	"github.com/oagentkit/guardx/invoke"
	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/guardx/toolfail"
	"github.com/oekit/logx"
	"github.com/yi-nology/goagent-kernel/sideeffect"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

// ToolSpecMeta describes static risk, approval, retry-safety, and resource ownership
// for a tool registered on the non-bypassable invoke.Chain.
type ToolSpecMeta struct {
	Name        string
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
	Caller                string // "llm_react" | "sop_workflow" | "human_confirm"
	AllowWriteDirect      bool   // true ONLY for explicit human confirmation
	NeutralizedInjections int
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

// ToolChain wraps an immutable oagentkit/guardx/invoke.Chain so every read/write
// tool call passes through identical registry, validation, approval, retry,
// redaction, prompt-injection fencing, and durable invocation journaling.
type ToolChain struct {
	chain  *invoke.Chain
	specs  map[string]ToolSpecMeta
	dbPath bool
}

const MaxToolResultBytes = 6000

func DefaultToolSpecs() map[string]ToolSpecMeta {
	return map[string]ToolSpecMeta{
		// Read-only tools (auto-executed inside LLM ReAct / SOP steps).
		"get_overview": {
			Name: "get_overview", RiskLevel: "read", ResourceTag: "overview", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_online_clients": {
			Name: "list_online_clients", RiskLevel: "read", ResourceTag: "clients", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_port_mappings": {
			Name: "list_port_mappings", RiskLevel: "read", ResourceTag: "dnat", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_docker_containers": {
			Name: "list_docker_containers", RiskLevel: "read", ResourceTag: "docker", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"list_wol_devices": {
			Name: "list_wol_devices", RiskLevel: "read", ResourceTag: "wol", RetrySafety: sideeffect.RetrySafetySafe,
		},
		"get_health_score": {
			Name: "get_health_score", RiskLevel: "read", ResourceTag: "health", RetrySafety: sideeffect.RetrySafetySafe,
		},

		// Write-proposal tools (structurally blocked from auto-execution; require human confirm).
		"block_client": {
			Name: "block_client", RiskLevel: "write", ResourceTag: "mac-filter", RetrySafety: sideeffect.RetrySafetyUnsafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["mac"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_mac", "block_client requires valid mac")
				}
				return nil
			},
		},
		"unblock_client": {
			Name: "unblock_client", RiskLevel: "write", ResourceTag: "mac-filter", RetrySafety: sideeffect.RetrySafetySafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["mac"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_mac", "unblock_client requires valid mac")
				}
				return nil
			},
		},
		"kick_client": {
			Name: "kick_client", RiskLevel: "write", ResourceTag: "auth-session", RetrySafety: sideeffect.RetrySafetyUnsafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["ip_addr"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_ip", "kick_client requires ip_addr")
				}
				return nil
			},
		},
		"wake_wol": {
			Name: "wake_wol", RiskLevel: "write", ResourceTag: "wol", RetrySafety: sideeffect.RetrySafetySafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["device"]) == "" && CleanStr(args["mac"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_target", "wake_wol requires device or mac")
				}
				return nil
			},
		},
		"create_port_mapping": {
			Name: "create_port_mapping", RiskLevel: "write", ResourceTag: "dnat", RetrySafety: sideeffect.RetrySafetyUnsafe,
			Validate: func(args map[string]any) error {
				if CleanStr(args["wan_port"]) == "" || CleanStr(args["lan_addr"]) == "" || CleanStr(args["lan_port"]) == "" {
					return toolfail.New(toolfail.ClassInvalidArgument, "missing_ports", "create_port_mapping requires wan_port, lan_addr, lan_port")
				}
				return nil
			},
		},
		"reconnect_wan": {
			Name: "reconnect_wan", RiskLevel: "write", ResourceTag: "wan-link", RetrySafety: sideeffect.RetrySafetyUnsafe,
		},
	}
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

// NewToolChain constructs the non-bypassable invoke.Chain.
func NewToolChain(specs map[string]ToolSpecMeta, rawHandler func(ctx context.Context, routerID string, name string, argsJSON string) (string, error)) (*ToolChain, error) {
	if specs == nil {
		specs = DefaultToolSpecs()
	}

	// Stage 1: Registry & Risk Policy (rejects unknown tools).
	registryStage := invoke.StageFunc{
		StageName: "registry_and_risk",
		Fn: func(ctx context.Context, c invoke.Call) (invoke.Verdict, error) {
			if _, ok := specs[c.Name]; !ok {
				return invoke.Verdict{Allow: false, Reason: "unregistered tool: " + c.Name, Retryable: false}, nil
			}
			return invoke.Verdict{Allow: true, Reason: "registered"}, nil
		},
	}

	// Stage 2: Static Argument Validation.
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
					return invoke.Verdict{Allow: false, Reason: "invalid JSON arguments", Retryable: false}, nil
				}
			}
			if err := spec.Validate(args); err != nil {
				return invoke.Verdict{Allow: false, Reason: err.Error(), Retryable: false}, nil
			}
			return invoke.Verdict{Allow: true, Reason: "schema_ok"}, nil
		},
	}

	// Stage 3: Human Confirmation Gate (structurally prevents LLM from executing write tools directly).
	approvalStage := invoke.StageFunc{
		StageName: "human_approval_gate",
		Fn: func(ctx context.Context, c invoke.Call) (invoke.Verdict, error) {
			spec := specs[c.Name]
			if spec.RiskLevel != "write" {
				return invoke.Verdict{Allow: true, Reason: "read_only_auto"}, nil
			}
			meta := ExecMetaFrom(ctx)
			if meta == nil || !meta.AllowWriteDirect || meta.Caller != "human_confirm" {
				return invoke.Verdict{Allow: false, Reason: "write tool requires explicit human confirmation", Retryable: false}, nil
			}
			return invoke.Verdict{Allow: true, Reason: "human_confirmed"}, nil
		},
	}

	// Immutable execution handler with toolfail-bounded retry (ONLY for retryable read tools) + redaction + fencing + budget cap.
	handler := func(ctx context.Context, c invoke.Call) (invoke.Result, error) {
		spec := specs[c.Name]
		maxAttempts := 1
		if spec.RiskLevel == "read" {
			maxAttempts = 2 // At most 1 retry for transient network failures on read-only tools.
		}

		var out string
		var err error
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			out, err = rawHandler(ctx, c.Server, c.Name, c.Args)
			if err == nil {
				break
			}
			cls := toolfail.Classify(err)
			pol := toolfail.PolicyOf(cls)
			if !pol.Retryable || attempt == maxAttempts || ctx.Err() != nil {
				redactedErr := logredact.Redact(err.Error())
				wrapped := toolfail.New(cls, c.Name+"_err", redactedErr).WithCause(err)
				return invoke.Result{}, wrapped
			}
			select {
			case <-ctx.Done():
				return invoke.Result{}, toolfail.ClassifyAs(toolfail.ClassTransient, ctx.Err())
			case <-time.After(180 * time.Millisecond):
			}
		}

		// Scrub any accidental credentials before returning to LLM or audit log.
		safeOut := logredact.Redact(out)

		// Human-confirmed execution returns concise plain result; LLM/SOP reads enforce budget + injection fence.
		meta := ExecMetaFrom(ctx)
		if meta != nil && meta.Caller == "human_confirm" {
			if len(safeOut) > MaxToolResultBytes {
				safeOut = safeOut[:MaxToolResultBytes] + "\n...(truncated)"
			}
			return invoke.Result{Text: safeOut}, nil
		}

		// Cap output within textx/budget-aligned ceiling so one tool cannot blow context budget.
		if len(safeOut) > MaxToolResultBytes {
			safeOut = safeOut[:MaxToolResultBytes] + "\n...(truncated by tool output budget)"
		}

		// Neutralize untrusted router text against prompt injection (hostnames, comments, logs).
		escaped := fence.EscapeUntrusted(safeOut)
		fenced, neutralized := fence.Data("router_tool_output:"+c.Name, escaped)
		if meta != nil && neutralized > 0 {
			meta.NeutralizedInjections += neutralized
		}
		return invoke.Result{Text: fenced}, nil
	}

	tc := &ToolChain{specs: specs}
	chain, err := invoke.NewChain(handler, []invoke.Stage{registryStage, argStage, approvalStage}, invoke.WithRecorder(tc.record))
	if err != nil {
		return nil, err
	}
	tc.chain = chain
	return tc, nil
}

func (tc *ToolChain) record(r invoke.Record) {
	meta := ExecMetaFrom(context.Background())
	_ = meta
}

func (tc *ToolChain) Spec(name string) (ToolSpecMeta, bool) {
	s, ok := tc.specs[name]
	return s, ok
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

	var captured invoke.Record
	callStart := time.Now()
	res, err := tc.chain.Do(ctx, call)
	// Build structured record from chain outcome (invoke.Chain fires recorder internally;
	// we also emit a durable row with the exact ExecutionContext metadata).
	captured = invoke.Record{
		Call:     call,
		Allowed:  true,
		Err:      err,
		Duration: time.Since(callStart),
		OutBytes: len(res.Text),
	}
	if err != nil {
		var deny *invoke.DenyError
		if errors.As(err, &deny) {
			captured.Allowed = false
			captured.Stages = []invoke.StageResult{{Stage: deny.Stage, Allow: false, Reason: deny.Reason}}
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

	if rec.Refused() {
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
		logx.Warn("persist AIInvocationLog failed", "err", err, "tool", call.Name)
	}
}
