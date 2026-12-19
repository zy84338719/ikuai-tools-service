package model

import "time"

// WOLDevice represents a saved LAN/office computer target for Wake-on-LAN.
type WOLDevice struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	Name        string    `gorm:"size:64;not null;uniqueIndex" json:"name"`
	MAC         string    `gorm:"size:32;not null" json:"mac"`
	RouterName  string    `gorm:"size:64" json:"router_name"`
	BroadcastIP string    `gorm:"size:64" json:"broadcast_ip"`
	Port        int       `gorm:"default:9" json:"port"`
	Comment     string    `gorm:"size:255" json:"comment"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (WOLDevice) TableName() string { return "wol_devices" }

// WOLSetting stores singleton hot-reloadable settings for WeCom bots and Bemfa voice WOL.
type WOLSetting struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	WeComEnabled    bool      `gorm:"default:false" json:"wecom_enabled"`
	WeComBotsJSON   string    `gorm:"type:text" json:"-"` // encrypted JSON []WeComBotCred
	WeComBotMasks   string    `gorm:"type:text" json:"-"` // JSON []WeComBotView (secrets masked)
	WeComAllowUsers string    `gorm:"size:512" json:"wecom_allow_users"`
	WeComWSURL      string    `gorm:"size:255" json:"wecom_ws_url"`
	BemfaEnabled    bool      `gorm:"default:false" json:"bemfa_enabled"`
	BemfaUID        string    `gorm:"size:128" json:"bemfa_uid"`
	BemfaTopic      string    `gorm:"size:128" json:"bemfa_topic"`
	BemfaTargetName string    `gorm:"size:64" json:"bemfa_target_name"`
	BemfaServer     string    `gorm:"size:128;default:bemfa.com" json:"bemfa_server"`
	BemfaPort       int       `gorm:"default:9503" json:"bemfa_port"`
	BemfaTLS        bool      `gorm:"default:true" json:"bemfa_tls"`
	BemfaProto      string    `gorm:"size:16;default:auto" json:"bemfa_proto"` // auto | mqtt | tcp
	DefaultRouter   string    `gorm:"size:64" json:"default_router"`
	DefaultMode     string    `gorm:"size:32;default:router_then_udp" json:"default_mode"` // router_api | router_then_udp | udp_only
	UpdatedAt       time.Time `json:"updated_at"`
}

func (WOLSetting) TableName() string { return "wol_settings" }

// WOLLog records every Wake-on-LAN trigger across Web, WeCom, Bemfa, and Home Assistant.
type WOLLog struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	DeviceName string    `gorm:"size:64" json:"device_name"`
	MAC        string    `gorm:"size:32;index" json:"mac"`
	RouterName string    `gorm:"size:64" json:"router_name"`
	Channel    string    `gorm:"size:32" json:"channel"` // web | wecom | bemfa | ha
	Actor      string    `gorm:"size:128" json:"actor"`  // WeCom userid / bot label / user
	Method     string    `gorm:"size:32" json:"method"` // router_api | udp_magic
	Success    bool      `gorm:"default:false" json:"success"`
	Message    string    `gorm:"size:255" json:"message"`
	CreatedAt  time.Time `json:"created_at"`
}

func (WOLLog) TableName() string { return "wol_logs" }
