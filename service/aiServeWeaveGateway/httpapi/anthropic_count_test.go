package httpapi_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
)

func TestAnthropicCountTokensThroughTunnel(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier()})
	snapshot := nativeSnapshot("backend-1", "claude-x", true)
	snapshot.Discovery.Models[0].Capabilities[runtime.CapabilityMessagesTokenCount] = runtime.CapabilityEvidence{Level: runtime.SupportSupported}
	const input = `{"model":"claude-x(high)[1m]","messages":[{"role":"user","content":"hello"}],"inference_geo":"us"}`
	connectNode(t, h, "node-a", "backend-1", snapshot, func(req *tunnelv1.RequestHeaders, _ [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
		if req.Operation != tunnelv1.Operation_OPERATION_MESSAGES_COUNT_TOKENS {
			return errors.New("expected the dedicated count operation")
		}
		got, err := tunnelwire.UnmarshalMessagesRequest(req.Payload)
		if err != nil || got.Model != "claude-x" || got.TenantID == "" || got.KeyID == "" || string(got.JSON) != input ||
			got.APIVersion != "2023-06-01" || got.BetaFeatures != "new-capability" ||
			len(got.Headers) != 1 || got.Headers.Get("Anthropic-New-Capability") != "first" {
			return errors.New("count request changed or lost protocol information")
		}
		payload, err := tunnelwire.MarshalMessagesTokenCount(runtime.MessagesTokenCount{InputTokens: 173, Header: http.Header{
			"Retry-After": {time.Now().Add(12 * time.Second).UTC().Format(http.TimeFormat)}, "X-Should-Retry": {"false"},
		}})
		if err != nil {
			return err
		}
		return reply(gatewaytest.DataFrame(payload))
	})
	for _, path := range []string{"/v1/messages/count_tokens", "/v1/v1/messages/count_tokens"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path+"?beta=true", strings.NewReader(input))
		req.Header.Set("X-Api-Key", goodKey)
		req.Header.Set("Anthropic-Api-Key", "not-an-upstream-credential")
		req.Header.Set("Anthropic-Dangerous-Direct-Browser-Access", "true")
		req.Header.Set("Anthropic-Version", "2023-06-01")
		req.Header.Set("Anthropic-Beta", "new-capability")
		req.Header.Add("Anthropic-New-Capability", "first")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var count runtime.MessagesTokenCount
		if err != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(body, &count) != nil || count.InputTokens != 173 {
			t.Fatalf("%s: status=%d body=%s err=%v", path, resp.StatusCode, body, err)
		}
		if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err != nil || seconds < 1 || seconds > 12 || resp.Header.Get("X-Should-Retry") != "false" {
			t.Fatalf("retry headers not preserved: %v", resp.Header)
		}
	}
}
