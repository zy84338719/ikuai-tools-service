package model

import (
	"strings"
	"time"

	"github.com/zy84338719/ikuai-tools-service/internal/pkg/crypto"
)

const (
	RouterModeDirect = "direct"
	RouterModeAgent  = "agent"
)

// Router represents a managed iKuai router instance (either direct HTTP v4 or
// cross-network via a paired ikuai-agent).
type Router struct {
	ID            uint      `gorm:"primaryKey" json:"id"`
	Name          string    `gorm:"uniqueIndex;size:64;not null" json:"name"`
	Mode          string    `gorm:"size:16;default:direct" json:"mode"` // direct | agent
	AgentID       string    `gorm:"index;size:64" json:"agent_id"`
	BaseURL       string    `gorm:"size:255" json:"base_url"`
	Token         string    `gorm:"size:512" json:"-"` // AES-256-GCM sealed via oekit/pkg/secretx
	Insecure      bool      `gorm:"default:true" json:"insecure"`
	Timeout       int       `gorm:"default:30" json:"timeout"`
	Status        int8      `gorm:"default:1" json:"status"` // 1=enabled, 0=disabled
	LastStatus    string    `gorm:"size:24;default:unknown" json:"last_status"`
	LastLatency   int64     `gorm:"default:0" json:"last_latency"`
	RouterVersion string    `gorm:"size:128" json:"router_version"`
	LastSeenAt    time.Time `json:"last_seen_at"`
	Comment       string    `gorm:"size:255" json:"comment"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (Router) TableName() string {
	return "routers"
}

// SetPlainToken encrypts and stores a router API token.
func (r *Router) SetPlainToken(plain string) error {
	sealed, err := crypto.Encrypt(strings.TrimSpace(plain))
	if err != nil {
		return err
	}
	r.Token = sealed
	return nil
}

// PlainToken returns the decrypted router API token.
func (r *Router) PlainToken() (string, error) {
	return crypto.Decrypt(r.Token)
}

type RouterResp struct {
	ID            uint      `json:"id"`
	Name          string    `json:"name"`
	Mode          string    `json:"mode"`
	AgentID       string    `json:"agent_id"`
	BaseURL       string    `json:"base_url"`
	Insecure      bool      `json:"insecure"`
	Timeout       int       `json:"timeout"`
	Status        int8      `json:"status"`
	LastStatus    string    `json:"last_status"`
	LastLatency   int64     `json:"last_latency"`
	RouterVersion string    `json:"router_version"`
	LastSeenAt    time.Time `json:"last_seen_at"`
	Comment       string    `json:"comment"`
	HasToken      bool      `json:"has_token"`
	TokenMasked   string    `json:"token_masked"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (r *Router) ToResp() *RouterResp {
	mode := r.Mode
	if mode == "" {
		mode = RouterModeDirect
	}
	plain, _ := r.PlainToken()
	return &RouterResp{
		ID:            r.ID,
		Name:          r.Name,
		Mode:          mode,
		AgentID:       r.AgentID,
		BaseURL:       r.BaseURL,
		Insecure:      r.Insecure,
		Timeout:       r.Timeout,
		Status:        r.Status,
		LastStatus:    r.LastStatus,
		LastLatency:   r.LastLatency,
		RouterVersion: r.RouterVersion,
		LastSeenAt:    r.LastSeenAt,
		Comment:       r.Comment,
		HasToken:      plain != "",
		TokenMasked:   crypto.Mask(plain),
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
}
