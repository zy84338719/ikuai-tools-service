package model

import "time"

// DockerDigestBaseline tracks the last checked local/upstream digest per container
// so iKuai Docker containers can report "已是最新" vs "有新版本" cleanly.
type DockerDigestBaseline struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	RouterName     string    `gorm:"uniqueIndex:idx_docker_ctr;size:64;not null" json:"router_name"`
	ContainerName  string    `gorm:"uniqueIndex:idx_docker_ctr;size:128;not null" json:"container_name"`
	Image          string    `gorm:"size:255" json:"image"`
	LocalDigest    string    `gorm:"size:128" json:"local_digest"`
	UpstreamDigest string    `gorm:"size:128" json:"upstream_digest"`
	LatestTag      string    `gorm:"size:128" json:"latest_tag"`
	UpdateStatus   string    `gorm:"size:32;default:unknown" json:"update_status"` // up_to_date | update_available | unknown
	CheckedAt      time.Time `json:"checked_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (DockerDigestBaseline) TableName() string { return "docker_digest_baselines" }
