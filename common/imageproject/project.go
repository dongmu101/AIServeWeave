// Package imageproject defines the Studio storage contract. Assets are opaque
// project-local ids, never object store URLs.
package imageproject

import (
	"encoding/json"
	"time"
)

const (
	Prefix      = "ip_"
	AssetPrefix = "ipa_"
	Biz         = "studio_image_project"
	History     = 100
	MaxProjects = 200
)

type Command struct {
	Action   string          `json:"action"`
	ID       string          `json:"id,omitempty"`
	Base     int64           `json:"base_version,omitempty"`
	Restore  int64           `json:"restore,omitempty"`
	Name     string          `json:"name,omitempty"`
	Document json.RawMessage `json:"document,omitempty"`
}
type Project struct {
	ID        string          `json:"id" gorm:"primaryKey"`
	Version   int64           `json:"version" gorm:"primaryKey;autoIncrement:false"`
	TenantID  string          `json:"-" gorm:"index:idx_image_projects_owner,priority:1"`
	UserID    string          `json:"-" gorm:"index:idx_image_projects_owner,priority:2"`
	Name      string          `json:"name"`
	Cover     string          `json:"cover,omitempty"`
	Document  json.RawMessage `json:"document,omitempty" gorm:"type:text;serializer:json"`
	UpdatedAt time.Time       `json:"updated_at" gorm:"index:idx_image_projects_owner,priority:3;autoUpdateTime:false"`
}

func (Project) TableName() string { return "studio_image_projects" }

type Result struct {
	Project *Project  `json:"project,omitempty"`
	Items   []Project `json:"items,omitempty"`
}

// Cover is denormalized so that listing projects never loads their layer stacks.
func Cover(doc json.RawMessage) string {
	var v struct{ Cover string }
	_ = json.Unmarshal(doc, &v)
	return v.Cover
}
