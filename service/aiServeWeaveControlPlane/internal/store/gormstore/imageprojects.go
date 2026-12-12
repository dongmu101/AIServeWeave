package gormstore

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	ip "AIServeWeave/common/imageproject"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

func (s *Store) ImageProject(ctx context.Context, o store.StudioOwner, c ip.Command, now time.Time) (out ip.Result, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		owner := func() *gorm.DB {
			return tx.Model(&ip.Project{}).Where("tenant_id = ? AND user_id = ?", o.TenantID, o.UserID)
		}
		latest := func() *gorm.DB { return owner().Select("id, MAX(version)").Group("id") }
		if c.Action == "list" {
			return owner().Omit("document").Where("(id,version) IN (?)", latest()).Order("updated_at DESC,id").Limit(ip.MaxProjects).Find(&out.Items).Error
		}
		var p ip.Project
		if c.Action == "create" {
			var count int64
			if e := owner().Distinct("id").Count(&count).Error; e != nil {
				return e
			}
			if count >= ip.MaxProjects {
				return store.ErrStudioLimit
			}
			p = ip.Project{ID: c.ID, TenantID: o.TenantID, UserID: o.UserID}
		} else {
			q := owner().Where("id = ?", c.ID).Order("version DESC")
			if c.Action != "get" && c.Action != "versions" {
				q = q.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if e := q.Take(&p).Error; e != nil {
				return e
			}
			switch c.Action {
			case "get":
				out.Project = &p
				return nil
			case "versions":
				return owner().Omit("document").Where("id = ?", c.ID).Order("version DESC").Find(&out.Items).Error
			case "delete":
				if e := owner().Where("id = ?", c.ID).Delete(&ip.Project{}).Error; e != nil {
					return e
				}
				// Use the existing pending-file sweep to retry object deletion.
				return tx.Model(&model.File{}).Where("tenant_id = ? AND biz_type = ? AND biz_id = ?", o.TenantID, ip.Biz, p.ID).Update("status", model.FileStatusPending).Error
			}
			if p.Version != c.Base {
				return store.ErrStudioFlowChanged
			}
			if c.Action == "restore" {
				var old ip.Project
				if e := owner().Where("id = ? AND version = ?", c.ID, c.Restore).Take(&old).Error; e != nil {
					return e
				}
				c.Name, c.Document = old.Name, old.Document
			}
		}
		p.Version++
		p.Name = c.Name
		p.Document = c.Document
		p.Cover = ip.Cover(p.Document)
		p.UpdatedAt = now
		if e := tx.Create(&p).Error; e != nil {
			// A concurrent append can commit while PostgreSQL waits on the previous version.
			if errors.Is(translate(e), store.ErrConflict) {
				return store.ErrStudioFlowChanged
			}
			return e
		}
		out.Project = &p
		if p.Version > ip.History {
			return owner().Where("id = ? AND version <= ?", p.ID, p.Version-ip.History).Delete(&ip.Project{}).Error
		}
		return nil
	})
	return out, translate(err)
}
