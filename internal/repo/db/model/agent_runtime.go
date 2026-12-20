package model

import "time"

// AIPendingAction persists AI-proposed mutating operations across restarts and
// backs the goagent-kernel/sideeffect single-winner idempotency & lease contract.
type AIPendingAction struct {
	ID            string     `gorm:"primaryKey;size:64" json:"id"`
	SessionID     string     `gorm:"index;size:64" json:"session_id"`
	RouterID      string     `gorm:"index;size:64;not null" json:"router_id"`
	Resource      string     `gorm:"index;size:128;not null" json:"resource"`
	ToolName      string     `gorm:"index;size:64;not null" json:"tool_name"`
	Title         string     `gorm:"size:255;not null" json:"title"`
	Summary       string     `gorm:"size:512" json:"summary"`
	ParamsJSON    string     `gorm:"type:text" json:"-"`
	PayloadDigest string     `gorm:"size:64;not null" json:"payload_digest"`
	IdempotencyKey string    `gorm:"uniqueIndex;size:191;not null" json:"idempotency_key"`
	RetrySafety   string     `gorm:"size:24;default:unsafe" json:"retry_safety"` // safe | unsafe | unknown
	Status        string     `gorm:"index;size:32;not null" json:"status"`       // pending | executing | executed | rejected | failed | uncertain | expired
	Result        string     `gorm:"type:text" json:"result,omitempty"`
	Error         string     `gorm:"type:text" json:"error,omitempty"`
	FailureClass  string     `gorm:"size:32" json:"failure_class,omitempty"`
	Retryable     bool       `json:"retryable"`
	FenceToken       uint64     `gorm:"default:0" json:"fence_token"`
	HolderID         string     `gorm:"size:64" json:"-"`
	IntentExpires    *time.Time `json:"intent_expires,omitempty"`
	ResourceHolder   string     `gorm:"index;size:64" json:"-"`
	ResourceExpires  *time.Time `json:"-"`
	ReconcileHolder  string     `gorm:"size:64" json:"-"`
	ReconcileExpires *time.Time `json:"-"`
	CreatedAt        time.Time  `gorm:"index" json:"created_at"`
	ExpiresAt     time.Time  `gorm:"index" json:"expires_at"`
	DecidedAt     *time.Time `json:"decided_at,omitempty"`
}

func (AIPendingAction) TableName() string { return "ai_pending_actions" }

// AIInvocationLog is the durable Tool Invocation Journal (inspired by
// goagent-kernel/invocation + oagentkit/guardx/invoke.Record).
type AIInvocationLog struct {
	ID                    uint      `gorm:"primaryKey" json:"id"`
	CallID                string    `gorm:"index;size:64" json:"call_id"`
	SessionID             string    `gorm:"index;size:64" json:"session_id"`
	RouterID              string    `gorm:"index;size:64" json:"router_id"`
	Caller                string    `gorm:"size:64" json:"caller"`
	ToolName              string    `gorm:"index;size:64;not null" json:"tool_name"`
	RiskLevel             string    `gorm:"size:16" json:"risk_level"` // read | write
	Allowed               bool      `json:"allowed"`
	Acted                 bool      `json:"acted"`
	Status                string    `gorm:"index;size:32" json:"status"` // executed | refused | failed | pending_approval
	FailureClass          string    `gorm:"index;size:32" json:"failure_class,omitempty"`
	Retryable             bool      `json:"retryable"`
	DurationMs            int64     `json:"duration_ms"`
	ResultBytes           int       `json:"result_bytes"`
	NeutralizedInjections int       `json:"neutralized_injections"`
	StagesJSON            string    `gorm:"type:text" json:"stages_json,omitempty"`
	Detail                string    `gorm:"size:512" json:"detail,omitempty"`
	CreatedAt             time.Time `gorm:"index" json:"created_at"`
}

func (AIInvocationLog) TableName() string { return "ai_invocation_logs" }

// AIWorkflowRun stores deterministic Go-orchestrated diagnostic SOP executions
// (embodying "编排是代码，LLM 只做单环节").
type AIWorkflowRun struct {
	ID            uint       `gorm:"primaryKey" json:"id"`
	RunID         string     `gorm:"uniqueIndex;size:64;not null" json:"run_id"`
	WorkflowID    string     `gorm:"index;size:64;not null" json:"workflow_id"`
	WorkflowTitle string     `gorm:"size:128" json:"workflow_title"`
	RouterID      string     `gorm:"index;size:64" json:"router_id"`
	Target        string     `gorm:"size:128" json:"target"`
	Status        string     `gorm:"index;size:24;not null" json:"status"` // running | completed | failed | aborted
	StepsJSON     string     `gorm:"type:text" json:"-"`
	SummaryMD     string     `gorm:"type:text" json:"summary_md,omitempty"`
	DurationMs    int64      `json:"duration_ms"`
	CreatedAt     time.Time  `gorm:"index" json:"created_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
}

func (AIWorkflowRun) TableName() string { return "ai_workflow_runs" }
