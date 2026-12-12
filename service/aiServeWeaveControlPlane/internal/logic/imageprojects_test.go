package logic_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	ip "AIServeWeave/common/imageproject"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
)

func TestImageProjectOwnershipAndVersions(t *testing.T) {
	s, _, owner := newStudioFlowService(t)
	ctx := t.Context()
	c := ip.Command{Action: "create", Name: "demo", Document: json.RawMessage(`{"width":1024,"height":1024,"layers":[],"history":[]}`)}
	first, err := s.ImageProject(ctx, owner, c)
	if err != nil {
		t.Fatal(err)
	}
	c.ID = first.Project.ID
	c.Action = "save"
	c.Base = 1
	bad := c
	bad.Document = json.RawMessage(`{"width":512,"height":512,"layers":[],"history":[],"cover":"../foreign"}`)
	if _, err = s.ImageProject(ctx, owner, bad); !errors.Is(err, logic.ErrInvalidInput) {
		t.Fatal("accepted invalid project asset", err)
	}
	c.Name = "second"
	if _, err = s.ImageProject(ctx, owner, c); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ImageProject(ctx, owner, c); !errors.Is(err, logic.ErrStudioFlowChanged) {
		t.Fatalf("stale save: %v", err)
	}
	other := owner
	other.UserID = "different"
	if _, err = s.ImageProject(ctx, other, c); !errors.Is(err, logic.ErrNotFound) {
		t.Fatalf("foreign access: %v", err)
	}
	c.Action = "restore"
	c.Base = 2
	c.Restore = 1
	restored, err := s.ImageProject(ctx, owner, c)
	if err != nil || restored.Project.Name != "demo" || restored.Project.Version != 3 {
		t.Fatal(restored, err)
	}
	_, err = s.RegisterFile(ctx, logic.RegisterFileParams{ID: "ipa_test", TenantID: owner.TenantID, Storage: "tenant", ObjectKey: "studio/test", BizType: ip.Biz, BizID: c.ID, Kind: "upload"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteFile(ctx, "ipa_test", 12, "", "image/png"); err != nil {
		t.Fatal(err)
	}
	before := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	files, err := s.ListFiles(ctx, logic.FileListParams{Storage: "tenant", TenantID: owner.TenantID, Before: before})
	if err != nil || len(files) != 0 {
		t.Fatal("live project should survive retention sweep", files, err)
	}
	c.Action = "delete"
	if _, err = s.ImageProject(ctx, owner, c); err != nil {
		t.Fatal(err)
	}
	files, err = s.ListFiles(ctx, logic.FileListParams{Status: "pending", Before: before})
	if err != nil || len(files) != 1 || files[0].ID != "ipa_test" {
		t.Fatal("project asset not scheduled for deletion", files, err)
	}
	c.Action = "get"
	if _, err = s.ImageProject(ctx, owner, c); !errors.Is(err, logic.ErrNotFound) {
		t.Fatal(err)
	}
}
func TestPlatformAPIMart(t *testing.T) {
	s := newNodeProviderService(t)
	key := "test-key-fake-4567"
	ctx := t.Context()
	c := logic.NodeProviderInput{Kind: "apimart", APIKey: &key}
	got, err := s.PutNodeProvider(ctx, platformActor(), "gpu-1", "remote-apimart", c)
	if err != nil || got.Provider.KeyLast4 != "4567" {
		t.Fatal(err)
	}
	c.APIKey = nil
	if updated, e := s.PutNodeProvider(ctx, platformActor(), "gpu-1", "remote-apimart", c); e != nil || updated.Provider.KeyLast4 != "4567" {
		t.Fatal("key reuse", e)
	}
	c.APIKey = &key
	c.Models = []string{"another-model"}
	if _, err = s.PutNodeProvider(ctx, platformActor(), "gpu-1", "remote-apimart", c); err == nil {
		t.Fatal("model substitution accepted")
	}
	c.Models = nil
	c.BaseURL = "https://wrong.example"
	if _, err = s.PutNodeProvider(ctx, platformActor(), "gpu-1", "remote-apimart", c); err == nil {
		t.Fatal("endpoint substitution accepted")
	}
}
