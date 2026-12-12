package memstore

import (
	"context"
	"sort"
	"time"

	ip "AIServeWeave/common/imageproject"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

func (s *Store) ImageProject(_ context.Context, o store.StudioOwner, c ip.Command, now time.Time) (out ip.Result, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.projects == nil {
		s.projects = map[string][]ip.Project{}
	}
	owns := func(p ip.Project) bool { return p.TenantID == o.TenantID && p.UserID == o.UserID }
	add := func(p ip.Project) { p.Document = nil; out.Items = append(out.Items, p) }
	if c.Action == "list" || c.Action == "create" {
		for _, v := range s.projects {
			p := v[len(v)-1]
			if owns(p) {
				add(p)
			}
		}
		if c.Action == "list" {
			sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].UpdatedAt.After(out.Items[j].UpdatedAt) })
			return
		}
		if len(out.Items) >= ip.MaxProjects {
			return ip.Result{}, store.ErrStudioLimit
		}
		out.Items = nil
	}
	vs := s.projects[c.ID]
	var v int64
	if c.Action != "create" {
		if len(vs) == 0 || !owns(vs[0]) {
			return out, store.ErrNotFound
		}
		p := vs[len(vs)-1]
		v = p.Version
		switch c.Action {
		case "get":
			out.Project = &p
			return
		case "versions":
			for i := len(vs) - 1; i >= 0; i-- {
				add(vs[i])
			}
			return
		case "delete":
			delete(s.projects, c.ID)
			for id, f := range s.files {
				if f.TenantID == o.TenantID && f.BizType == ip.Biz && f.BizID == c.ID {
					f.Status = model.FileStatusPending
					s.files[id] = f
				}
			}
			return
		}
		if c.Base != v {
			return out, store.ErrStudioFlowChanged
		}
		if c.Action == "restore" {
			i := c.Restore - vs[0].Version
			if i < 0 || i >= int64(len(vs)) {
				return out, store.ErrNotFound
			}
			c.Name, c.Document = vs[i].Name, vs[i].Document
		}
	}
	p := ip.Project{ID: c.ID, TenantID: o.TenantID, UserID: o.UserID, Name: c.Name, Document: c.Document, Version: v + 1, UpdatedAt: now}
	p.Cover = ip.Cover(p.Document)
	vs = append(vs, p)
	s.projects[c.ID] = vs[max(0, len(vs)-ip.History):]
	out.Project = &p
	return
}
