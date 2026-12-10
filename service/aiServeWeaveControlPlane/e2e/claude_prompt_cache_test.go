package e2e_test

import (
	"context"
	"net/http"
	"testing"

	"AIServeWeave/common/pricing"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/types"
)

func TestTenantClaudePromptCacheOverHTTP(t *testing.T) {
	h := newHarness(t)
	_, owner := bootstrap(h, "Cache", "cache-owner@example.com")
	_, other := bootstrap(h, "Other", "other-cache-owner@example.com")
	const profilePath = "/admin/v1/tenants/current"
	const writePath = "/admin/v1/tenants/claude-prompt-cache"

	assertTTL := func(session, want string) {
		t.Helper()
		var profile types.TenantProfileResponse
		if status := h.call(http.MethodGet, profilePath, session, nil, &profile); status != http.StatusOK || profile.ClaudePromptCacheTTL != want {
			t.Fatalf("profile status = %d, TTL = %q, want 200 and %q", status, profile.ClaudePromptCacheTTL, want)
		}
	}
	assertTTL(owner, pricing.PromptCacheTTL5m)
	var key types.CreateAPIKeyResponse
	if status := h.call(http.MethodPost, "/admin/v1/apikeys", owner, types.CreateAPIKeyRequest{Name: "cache"}, &key); status != http.StatusCreated {
		t.Fatalf("create key status = %d", status)
	}
	if status := h.call(http.MethodPost, "/admin/v1/users", owner, types.CreateUserRequest{
		Email: "cache-member@example.com", Password: ownerPassword, Name: "Member", Role: "member",
	}, nil); status != http.StatusCreated {
		t.Fatalf("create member status = %d", status)
	}
	member := loginTenant(t, h, "cache-member@example.com", ownerPassword)
	hour := types.ClaudePromptCacheSetting{TTL: pricing.PromptCacheTTL1h}
	if status := h.call(http.MethodPut, writePath, member, hour, nil); status != http.StatusForbidden {
		t.Fatalf("member write status = %d", status)
	}
	if status := h.call(http.MethodPut, writePath, owner, types.ClaudePromptCacheSetting{TTL: "30m"}, nil); status != http.StatusBadRequest {
		t.Fatalf("unsupported TTL status = %d", status)
	}
	generation := h.revocations.current()
	var saved types.ClaudePromptCacheSetting
	if status := h.call(http.MethodPut, writePath, owner, hour, &saved); status != http.StatusOK || saved != hour {
		t.Fatalf("owner write status = %d, result = %+v", status, saved)
	}
	if h.revocations.current() == generation {
		t.Fatal("saving did not invalidate cached verification")
	}
	assertTTL(member, pricing.PromptCacheTTL1h)
	assertTTL(other, pricing.PromptCacheTTL5m)
	identity, err := gatewayVerifier(h, newSteppableClock()).Verify(context.Background(), key.Key)
	if err != nil || identity.ClaudePromptCacheTTL != pricing.PromptCacheTTL1h {
		t.Fatalf("verified TTL = %q, error = %v", identity.ClaudePromptCacheTTL, err)
	}
}
