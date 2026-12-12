package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store/memstore"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/svc"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/types"
)

func TestOperatorTenantContacts(t *testing.T) {
	ctx := t.Context()
	service := logic.New(memstore.New(), runtime.NewSystemClock())
	tenant, owner, err := service.CreateTenant(ctx, "Test", "owner@example.com", "a-long-password", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = service.CreateTenant(ctx, "Other", "other@example.com", "a-long-password", ""); err != nil {
		t.Fatal(err)
	}
	actor := logic.Actor{TenantID: tenant.ID, UserID: owner.ID, Role: owner.Role}
	member, err := service.CreateUser(ctx, actor, "member@example.com", "a-long-password", "Alice", model.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	op := logic.Actor{TenantID: model.PlatformScope, UserID: "operator", Role: model.RolePlatformOperator}
	get := func(actor logic.Actor, query string, status int) types.OperatorTenant {
		t.Helper()
		req := httptest.NewRequestWithContext(withActor(ctx, actor), http.MethodGet, "/operator/v1/tenants?"+query, nil)
		w := httptest.NewRecorder()
		listTenants(&svc.ServiceContext{Logic: service})(w, req)
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d", query, w.Code, status)
		}
		if status != http.StatusOK {
			return types.OperatorTenant{}
		}
		var result types.TenantListResponse
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Items) != 1 || result.Items[0].ID != tenant.ID {
			t.Fatal(result, err)
		}
		return result.Items[0]
	}
	if row := get(op, "ids="+tenant.ID, 200); row.UserName != "" || row.Email != "" {
		t.Fatal("unexpected contact", row)
	}
	if row := get(op, "contact=1&ids="+tenant.ID, 200); row.UserName != owner.Name || row.Email != owner.Email {
		t.Fatal(row)
	}
	for _, q := range []string{"ALICE", "member%40example.com"} {
		if row := get(op, "contact=1&q="+q, 200); row.UserName != member.Name || row.Email != member.Email {
			t.Fatal(row)
		}
	}
	get(actor, "contact=1", 403)
	get(op, "contact=1&ids=", 400)
}
