package logic

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	ip "AIServeWeave/common/imageproject"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

func (s *Service) ImageProject(ctx context.Context, o store.StudioOwner, c ip.Command) (ip.Result, error) {
	bad := ip.Result{}
	if !validStudioOwner(o) {
		return bad, ErrInvalidInput
	}
	if c.Action != "create" && c.Action != "list" && !validStudioID(c.ID, ip.Prefix) {
		return bad, ErrInvalidInput
	}
	switch c.Action {
	case "create", "save":
		c.Name = strings.TrimSpace(c.Name)
		if !validFlowName(c.Name) || len(c.Document) == 0 || len(c.Document) > 1<<20 || c.Document[0] != '{' || !validProjectDocument(c.Document) {
			return bad, ErrInvalidInput
		}
		if c.Action == "create" {
			c.ID = model.NewID(ip.Prefix)
		} else if c.Base <= 0 {
			return bad, ErrInvalidInput
		}
	case "restore":
		if c.Base <= 0 || c.Restore <= 0 {
			return bad, ErrInvalidInput
		}
	case "list", "get", "versions", "delete":
	default:
		return bad, ErrInvalidInput
	}
	r, err := s.store.ImageProject(ctx, o, c, s.clock.Now())
	return r, translate(err)
}

var projectAsset = regexp.MustCompile("^ipa_[a-zA-Z0-9_-]{1,36}$")

func validProjectDocument(doc json.RawMessage) bool {
	var data struct {
		Width, Height int
		Cover         string
		Layers        []struct {
			ID, Asset, Mask         string
			W, H                    int
			X, Y, Rotation, Opacity float64
		}
		History []struct{ SVG string }
	}
	validSize := func(w, h int) bool { return w > 0 && h > 0 && w <= 16384 && h <= 16384 && w*h <= 1<<26 }
	asset := func(a string) bool { return a == "" || projectAsset.MatchString(a) }
	if json.Unmarshal(doc, &data) != nil || !validSize(data.Width, data.Height) || data.Layers == nil || data.History == nil || !asset(data.Cover) {
		return false
	}
	seen := map[string]bool{}
	for _, l := range data.Layers {
		if l.ID == "" || seen[l.ID] || !validSize(l.W, l.H) || !asset(l.Asset) || !asset(l.Mask) || l.Opacity < 0 || l.Opacity > 1 {
			return false
		}
		seen[l.ID] = true
	}
	for _, h := range data.History {
		if !asset(h.SVG) {
			return false
		}
	}
	return true
}
