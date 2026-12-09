package e2e

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/anthropic"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

type countVerifier struct{}

func (countVerifier) Verify(_ context.Context, key string) (httpapi.Identity, error) {
	if key != "tenant-fixture" {
		return httpapi.Identity{}, httpapi.ErrKeyRejected
	}
	return httpapi.Identity{TenantID: "tenant", KeyID: "key"}, nil
}

func TestAnthropicProviderCountAcrossFleet(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"claude-test"}]}`)
		case "/v1/messages/count_tokens":
			if r.Header.Get("X-Api-Key") != "upstream-fixture" || r.Header.Get("Anthropic-Fixture") != "enabled" {
				t.Error("upstream authentication or protocol selector was lost")
			}
			_, _ = io.WriteString(w, `{"input_tokens":173}`)
		default:
			t.Errorf("unexpected provider operation %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	f := newFleetWithBackend(t, 1, runtime.KindAnthropic, func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg.BaseURL, cfg.APIKey = upstream.URL, "upstream-fixture"
		return anthropic.New(cfg, deps)
	})
	f.awaitReady(f.replicas...)
	api := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{}), httpapi.Config{Verifier: countVerifier{}})
	defer api.Close()
	request := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens?beta=true", strings.NewReader(`{"model":"claude-test","messages":[]}`))
	request.Header.Set("X-Api-Key", "tenant-fixture")
	request.Header.Set("Anthropic-Fixture", "enabled")
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != `{"input_tokens":173}` {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}
