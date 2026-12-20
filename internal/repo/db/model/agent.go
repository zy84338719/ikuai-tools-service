package model

import (
	"time"

	"github.com/zy84338719/ikuai-tools-service/internal/pkg/crypto"
)

// AgentEnrollmentToken stores a hashed one-time pairing token used by a new
// ikuai-agent during its first connection.
type AgentEnrollmentToken struct {
	ID             uint       `gorm:"primaryKey" json:"id"`
	Name           string     `gorm:"size:64;not null" json:"name"`
	RouterComment  string     `gorm:"size:255" json:"router_comment"`
	TokenPrefix    string     `gorm:"size:16;not null" json:"token_prefix"`
	TokenHash      string     `gorm:"uniqueIndex;size:64;not null" json:"-"`
	PermissionMode string     `gorm:"size:32;default:read_proxy" json:"permission_mode"`
	ExpiresAt      time.Time  `json:"expires_at"`
	UsedAt         *time.Time `json:"used_at,omitempty"`
	UsedByAgentID  string     `gorm:"size:64" json:"used_by_agent_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (AgentEnrollmentToken) TableName() string { return "agent_enrollment_tokens" }

// Agent represents a paired cross-network ikuai-agent instance connected via
// CloudWeGo Kitex bidirectional stream.
type Agent struct {
	ID                  string    `gorm:"primaryKey;size:64" json:"id"`
	RouterName          string    `gorm:"uniqueIndex;size:64;not null" json:"router_name"`
	RouterID            uint      `gorm:"index" json:"router_id"`
	Hostname            string    `gorm:"size:128" json:"hostname"`
	Version             string    `gorm:"size:32" json:"version"`
	SecretEncrypted     string    `gorm:"size:512;not null" json:"-"`
	PermissionMode      string    `gorm:"size:32;default:read_proxy" json:"permission_mode"`
	LocalPermissionMode string    `gorm:"size:32;default:read_proxy" json:"local_permission_mode"`
	EffectivePermission string    `gorm:"size:32;default:read_proxy" json:"effective_permission"`
	ReportIntervalSec   int       `gorm:"default:15" json:"report_interval_sec"`
	Paused              bool      `gorm:"default:false" json:"paused"`
	Online              bool      `gorm:"-" json:"online"`
	RouterOnline        bool      `gorm:"default:false" json:"router_online"`
	RouterLatencyMs     int64     `gorm:"default:0" json:"router_latency_ms"`
	RouterVersion       string    `gorm:"size:128" json:"router_version"`
	BufferedReports     int       `gorm:"default:0" json:"buffered_reports"`
	UptimeSec           int64     `gorm:"default:0" json:"uptime_sec"`
	LastSeq             uint64    `gorm:"default:0" json:"last_seq"`
	LastSeenAt          time.Time `json:"last_seen_at"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

func (Agent) TableName() string { return "agents" }

func (a *Agent) SetSecret(plain string) error {
	sealed, err := crypto.Encrypt(plain)
	if err != nil {
		return err
	}
	a.SecretEncrypted = sealed
	return nil
}

func (a *Agent) PlainSecret() (string, error) {
	return crypto.Decrypt(a.SecretEncrypted)
}

// TelemetrySample stores a single time-stamped telemetry snapshot reported by
// an ikuai-agent (or archived from a direct router) for historical charts and
// zero-latency overview serving on cross-network routers.
type TelemetrySample struct {
	ID                uint      `gorm:"primaryKey" json:"id"`
	RouterName        string    `gorm:"index:idx_router_time;size:64;not null" json:"router_name"`
	AgentID           string    `gorm:"index;size:64" json:"agent_id"`
	CollectedAt       time.Time `gorm:"index:idx_router_time;not null" json:"collected_at"`
	IsBackfill        bool      `gorm:"default:false" json:"is_backfill"`
	SystemJSON        string    `gorm:"type:text" json:"system_json"`
	ResourcesJSON     string    `gorm:"type:text" json:"resources_json"`
	InterfacesJSON    string    `gorm:"type:text" json:"interfaces_json"`
	ClientsSummaryJSON string   `gorm:"type:text" json:"clients_summary_json"`
	TopClientsJSON    string    `gorm:"type:text" json:"top_clients_json"`
	ProtocolsJSON      string    `gorm:"type:text" json:"protocols_json"`
	NoticesJSON        string    `gorm:"type:text" json:"notices_json"`
	HomepageJSON       string    `gorm:"type:text" json:"homepage_json"`
	HealthScoreJSON    string    `gorm:"type:text" json:"health_score_json"`
	CreatedAt          time.Time `json:"created_at"`
}

func (TelemetrySample) TableName() string { return "telemetry_samples" }

// LLMConfig stores the OpenAI-compatible AI Assistant settings (encrypted key).
type LLMConfig struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	BaseURL        string    `gorm:"size:255" json:"base_url"`
	Model          string    `gorm:"size:128" json:"model"`
	FallbackModels string    `gorm:"size:512" json:"fallback_models"`
	APIKeyEnc      string    `gorm:"size:512" json:"-"`
	APIKeyMask     string    `gorm:"size:64" json:"api_key_mask"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (LLMConfig) TableName() string { return "llm_configs" }

func (c *LLMConfig) SetAPIKey(plain string) error {
	sealed, err := crypto.Encrypt(plain)
	if err != nil {
		return err
	}
	c.APIKeyEnc = sealed
	c.APIKeyMask = crypto.Mask(plain)
	return nil
}

func (c *LLMConfig) PlainAPIKey() (string, error) {
	return crypto.Decrypt(c.APIKeyEnc)
}

// ChatSession groups AI Assistant messages per router.
type ChatSession struct {
	ID         string    `gorm:"primaryKey;size:64" json:"id"`
	RouterName string    `gorm:"index;size:64" json:"router_name"`
	Title      string    `gorm:"size:255" json:"title"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (ChatSession) TableName() string { return "chat_sessions" }

// ChatMessage stores one message inside a ChatSession.
type ChatMessage struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	SessionID string    `gorm:"index;size:64;not null" json:"session_id"`
	Role      string    `gorm:"size:24;not null" json:"role"` // user | assistant | system
	Content   string    `gorm:"type:text;not null" json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

func (ChatMessage) TableName() string { return "chat_messages" }
