package gormstore_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	ip "AIServeWeave/common/imageproject"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store/gormstore"
)

func TestLiveImageProjects(t *testing.T) {
	migrationDatabases(t, func(t *testing.T, db *gorm.DB, _ string) {
		s := gormstore.New(db)
		ctx := t.Context()
		if err := s.MigrateAll(ctx, false); err != nil {
			t.Fatal(err)
		}
		owner := store.StudioOwner{TenantID: "tnt_test", UserID: "usr_test"}
		run := func(c ip.Command) ip.Result {
			r, e := s.ImageProject(ctx, owner, c, time.Now().UTC())
			if e != nil {
				t.Fatal(c.Action, e)
			}
			return r
		}
		c := ip.Command{Action: "create", ID: "ip_demo", Name: "工程一", Document: []byte(`{"width":500,"height":500,"cover":"ipa_a","layers":[],"history":[]}`)}
		run(c)
		c.Name = "工程二"
		c.Action = "save"
		c.Base = 1
		run(c)
		if _, err := s.ImageProject(ctx, owner, c, time.Now()); !errors.Is(err, store.ErrStudioFlowChanged) {
			t.Fatal("stale update", err)
		}
		list := run(ip.Command{Action: "list"}).Items
		if len(list) != 1 || list[0].Cover != "ipa_a" || list[0].Version != 2 || list[0].Document != nil {
			t.Fatalf("bad summary: %+v", list)
		}
		c.Action = "restore"
		c.Base = 2
		c.Restore = 1
		run(c)
		c.Action = "get"
		p := run(c).Project
		if p.Name != "工程一" || p.Version != 3 || !bytes.Equal(p.Document, c.Document) {
			t.Fatal(p)
		}
		c.Action = "save"
		c.Base = 3
		writes := make(chan error, 2)
		for range 2 {
			go func(cmd ip.Command) { _, e := s.ImageProject(ctx, owner, cmd, time.Now()); writes <- e }(c)
		}
		a, b := <-writes, <-writes
		if a == nil {
			a, b = b, a
		}
		if !errors.Is(a, store.ErrStudioFlowChanged) || b != nil {
			t.Fatalf("concurrent saves = %v and %v", a, b)
		}
		c.Action = "delete"
		run(c)
		if len(run(ip.Command{Action: "list"}).Items) != 0 {
			t.Fatal("undeleted project")
		}
	})
}
