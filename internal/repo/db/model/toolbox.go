package model

import "time"

// TimedClientBlock tracks temporary or permanent client MAC blocks created via
// the UI or Home Assistant integration so expired blocks are automatically
// removed by the oekit/timertask scheduler.
type TimedClientBlock struct {
	ID         uint       `gorm:"primaryKey" json:"id"`
	RouterName string     `gorm:"index;size:64;not null" json:"router_name"`
	MAC        string     `gorm:"index;size:32;not null" json:"mac"`
	ClientName string     `gorm:"size:128" json:"client_name"`
	RuleTag    string     `gorm:"size:64;not null" json:"rule_tag"`
	RuleID     int64      `gorm:"default:0" json:"rule_id"`
	Minutes    int        `gorm:"default:0" json:"minutes"` // 0 = permanent
	ExpiresAt  *time.Time `gorm:"index" json:"expires_at,omitempty"`
	Status     string     `gorm:"index;size:24;default:active" json:"status"` // active | expired | unblocked
	Reason     string     `gorm:"size:255" json:"reason"`
	CreatedAt  time.Time  `json:"created_at"`
	ClosedAt   *time.Time `json:"closed_at,omitempty"`
}

func (TimedClientBlock) TableName() string { return "timed_client_blocks" }
