package model

import "time"

// PortMappingLedger tracks ownership and metadata of managed DNAT rules per router.
type PortMappingLedger struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	RouterName   string    `gorm:"uniqueIndex:idx_router_dnat;size:64;not null" json:"router_name"`
	IkuaiRuleID  string    `gorm:"uniqueIndex:idx_router_dnat;size:64;not null" json:"ikuai_rule_id"`
	Owner        string    `gorm:"index;size:64;default:admin" json:"owner"`
	TagName      string    `gorm:"size:128" json:"tagname"`
	WanPort      string    `gorm:"size:128;not null" json:"wan_port"`
	LanAddr      string    `gorm:"size:64;not null" json:"lan_addr"`
	LanPort      string    `gorm:"size:128;not null" json:"lan_port"`
	Protocol     string    `gorm:"size:32;default:tcp" json:"protocol"`
	WanInterface string    `gorm:"size:128;default:wan1" json:"wan_interface"`
	Enabled      bool      `gorm:"default:true" json:"enabled"`
	Comment      string    `gorm:"size:255" json:"comment"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (PortMappingLedger) TableName() string { return "port_mapping_ledgers" }

// PortQuota defines per-owner DNAT mapping quotas across managed routers.
type PortQuota struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Owner     string    `gorm:"uniqueIndex;size:64;not null" json:"owner"`
	MaxPorts  int       `gorm:"default:20" json:"max_ports"`
	UsedPorts int       `gorm:"default:0" json:"used_ports"`
	Comment   string    `gorm:"size:255" json:"comment"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (PortQuota) TableName() string { return "port_quotas" }

// PortalAnnouncement holds system announcements shown on the portal dashboard.
type PortalAnnouncement struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Title     string    `gorm:"size:160;not null" json:"title"`
	Content   string    `gorm:"type:text;not null" json:"content"`
	Author    string    `gorm:"size:64;default:admin" json:"author"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (PortalAnnouncement) TableName() string { return "portal_announcements" }

// PortalSetting stores public branding/site settings for the portal.
type PortalSetting struct {
	Key       string    `gorm:"primaryKey;size:64" json:"key"`
	Value     string    `gorm:"type:text" json:"value"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (PortalSetting) TableName() string { return "portal_settings" }
