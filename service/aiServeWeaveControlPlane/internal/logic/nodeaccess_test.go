package logic_test

import (
	"errors"
	"testing"

	"AIServeWeave/common/apikey"
	"AIServeWeave/common/nodeaccess"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
)

func TestAgentSharingRequiresPlatformConfiguration(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	op := logic.Actor{TenantID: model.PlatformScope, Role: model.RolePlatformOperator, UserID: "operator"}
	permits := func(tenant string) bool {
		t.Helper()
		filter, err := f.svc.TenantAccountFilter(ctx, tenant)
		if err != nil {
			t.Fatal(err)
		}
		return filter("agent", "cli")
	}
	if permits(f.tenant.ID) {
		t.Fatal("unconfigured Agent was shared")
	}
	if _, err := f.svc.SetNodeAccessMode(ctx, f.ownerAt, "agent", []string{}, nodeaccess.ModeShared); !errors.Is(err, logic.ErrForbidden) {
		t.Fatal("tenant could enable sharing", err)
	}
	for _, mode := range []string{nodeaccess.ModeShared, nodeaccess.ModePrivate, nodeaccess.ModeDedicated} {
		tenants := []string{}
		if mode == nodeaccess.ModeDedicated {
			tenants = []string{f.tenant.ID}
		}
		entry, err := f.svc.SetNodeAccessMode(ctx, op, "agent", tenants, mode)
		if err != nil || entry.Mode != mode {
			t.Fatal(entry, err)
		}
		if permits(f.tenant.ID) != (mode != nodeaccess.ModePrivate) {
			t.Fatalf("wrong owner access in mode %s", mode)
		}
		if permits("other") != (mode == nodeaccess.ModeShared) {
			t.Fatalf("wrong other tenant access in mode %s", mode)
		}
	}
	if _, err := f.svc.SetNodeAccessMode(ctx, op, "agent", []string{f.tenant.ID}, nodeaccess.ModeShared); !errors.Is(err, logic.ErrInvalidInput) {
		t.Fatal("mixed shared and dedicated mode accepted", err)
	}
	if _, err := f.svc.SetNodeAccessMode(ctx, op, "agent", []string{}, nodeaccess.ModeSharedExcept); !errors.Is(err, logic.ErrInvalidInput) {
		t.Fatal("shared_except without excluded tenants accepted", err)
	}
	entry, err := f.svc.SetNodeAccessMode(ctx, op, "agent", []string{f.tenant.ID}, nodeaccess.ModeSharedExcept)
	if err != nil || entry.Mode != nodeaccess.ModeSharedExcept {
		t.Fatal(entry, err)
	}
	if permits(f.tenant.ID) || !permits("other") {
		t.Fatal("shared_except did not close only the excluded tenant")
	}
	listed, err := f.svc.ListNodeAccess(ctx, op)
	if err != nil || len(listed) != 1 || listed[0].Mode != nodeaccess.ModeSharedExcept || len(listed[0].Tenants) != 1 {
		t.Fatal("shared_except binding did not round-trip", listed, err)
	}
}

func TestApprovalWithSharingKeepsSharedExceptExclusions(t *testing.T) {
	f := newPlatformFixture(t)
	ctx := t.Context()
	tenant, _, err := f.svc.CreateTenant(ctx, "Blocked", "blocked@example.com", testPassword, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetNodeAccessMode(ctx, f.actor, "agent", []string{tenant.ID}, nodeaccess.ModeSharedExcept); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ApproveNodeWithSharing(ctx, f.actor, "agent", true); err != nil {
		t.Fatal(err)
	}
	rows, err := f.svc.ListNodeAccess(ctx, f.actor)
	if err != nil || len(rows) != 1 || rows[0].Mode != nodeaccess.ModeSharedExcept || len(rows[0].Tenants) != 1 {
		t.Fatal("sharing on approval dropped the exclusions", rows, err)
	}
	if err := f.svc.ApproveNodeWithSharing(ctx, f.actor, "agent", false); err != nil {
		t.Fatal(err)
	}
	if rows, err = f.svc.ListNodeAccess(ctx, f.actor); err != nil || rows[0].Mode != nodeaccess.ModePrivate {
		t.Fatal("approval without sharing did not make the node private", rows, err)
	}
}

func TestAgentApprovalDefaultsToPrivateAndCanOptIntoSharing(t *testing.T) {
	f := newPlatformFixture(t)
	for _, shared := range []bool{false, true} {
		if err := f.svc.ApproveNodeWithSharing(t.Context(), f.actor, "agent", shared); err != nil {
			t.Fatal(err)
		}
		rows, err := f.svc.ListNodeAccess(t.Context(), f.actor)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		want := nodeaccess.ModePrivate
		if shared {
			want = nodeaccess.ModeShared
		}
		if rows[0].Mode != want {
			t.Fatalf("approval stored %s, want %s", rows[0].Mode, want)
		}
	}
}

func TestDedicatedAgentAdmitsAllKeysOfSelectedTenantsOnly(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	op := logic.Actor{TenantID: model.PlatformScope, Role: model.RolePlatformOperator, UserID: "op"}
	newOwner := func(name string) logic.Actor {
		tenant, owner, err := f.svc.CreateTenant(ctx, name, name+"@example.com", testPassword, "")
		if err != nil {
			t.Fatal(err)
		}
		return logic.Actor{TenantID: tenant.ID, UserID: owner.ID, Role: owner.Role}
	}
	second, outsider := newOwner("second"), newOwner("outside")
	bind := func(ids ...string) {
		t.Helper()
		if _, err := f.svc.SetNodeAccessMode(ctx, op, "pool", ids, nodeaccess.ModeDedicated); err != nil {
			t.Fatal(err)
		}
	}
	check := func(key logic.CreatedKey, want bool) {
		t.Helper()
		v, err := f.svc.VerifyKeyHash(ctx, apikey.Hash(key.Plaintext))
		if err != nil || v.Nodes == nil || nodeaccess.Permits(v.TenantID, *v.Nodes, "pool") != want ||
			nodeaccess.CanConsider(v.TenantID, *v.Nodes, "pool") != want {
			t.Fatalf("key %s: want access %t, policy %+v, err %v", key.Key.ID, want, v.Nodes, err)
		}
	}
	first := f.mustCreateKey(f.ownerAt, "before")
	bind(second.TenantID, f.tenant.ID)
	other := f.mustCreateKey(second, "other")
	check(first, true)
	admin, err := f.svc.CreateUser(ctx, f.ownerAt, "admin@example.com", testPassword, "Admin", model.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	check(f.mustCreateKey(logic.Actor{UserID: admin.ID, TenantID: admin.TenantID, Role: admin.Role}, "after"), true)
	check(other, true)
	check(f.mustCreateKey(outsider, "outsider"), false)
	bind(f.tenant.ID)
	check(first, true)
	check(other, false)
}

func TestApprovalKeepsDedicatedAgent(t *testing.T) {
	f := newPlatformFixture(t)
	ctx := t.Context()
	tenant, _, err := f.svc.CreateTenant(ctx, "Pool", "pool@example.com", testPassword, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetNodeAccessMode(ctx, f.actor, "agent", []string{tenant.ID}, nodeaccess.ModeDedicated); err != nil {
		t.Fatal(err)
	}
	for _, shared := range []bool{false, true} {
		if err := f.svc.ApproveNodeWithSharing(ctx, f.actor, "agent", shared); err != nil {
			t.Fatal(err)
		}
		rows, err := f.svc.ListNodeAccess(ctx, f.actor)
		if err != nil || len(rows) != 1 || rows[0].Mode != nodeaccess.ModeDedicated || len(rows[0].Tenants) != 1 || rows[0].Tenants[0] != tenant.ID {
			t.Fatal("approval replaced dedicated list", rows, err)
		}
	}
}

func TestConcurrentApprovalAndDedicatedBinding(t *testing.T) {
	f := newPlatformFixture(t)
	ctx := t.Context()
	tenant, _, err := f.svc.CreateTenant(ctx, "Pool", "pool@example.com", testPassword, "")
	if err != nil {
		t.Fatal(err)
	}
	// Both orderings must leave the explicit allowlist intact.
	done := make(chan error, 1)
	go func() { done <- f.svc.ApproveNodeWithSharing(ctx, f.actor, "agent", true) }()
	_, bindErr := f.svc.SetNodeAccessMode(ctx, f.actor, "agent", []string{tenant.ID}, nodeaccess.ModeDedicated)
	if approveErr := <-done; approveErr != nil || bindErr != nil {
		t.Fatal(approveErr, bindErr)
	}
	rows, err := f.svc.ListNodeAccess(ctx, f.actor)
	if err != nil || len(rows) != 1 || rows[0].Mode != nodeaccess.ModeDedicated || len(rows[0].Tenants) != 1 || rows[0].Tenants[0] != tenant.ID {
		t.Fatal("concurrent approval replaced dedicated list", rows, err)
	}
}
