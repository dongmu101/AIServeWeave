package tunnelwire

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestMessagesProtocolMetadata(t *testing.T) {
	base := runtime.MessagesRequest{Model: "fixture", TenantID: "tenant", KeyID: "key", JSON: json.RawMessage(`{"messages":[]}`), APIVersion: "2023-06-01", BetaFeatures: "dangerous-tool-use-2026-09-03, future-feature-2099-01-01", Headers: http.Header{"Anthropic-Future-Capability": {"first", "second"}}}
	data, err := MarshalMessagesRequest(base)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalMessagesRequest(data)
	if err != nil || got.APIVersion != base.APIVersion || got.BetaFeatures != base.BetaFeatures || !reflect.DeepEqual(got.Headers, base.Headers) {
		t.Fatalf("protocol metadata lost: version=%q betas=%q error=%v", got.APIVersion, got.BetaFeatures, err)
	}
	for _, tc := range []struct{ version, betas string }{
		{"2023-06-01\r\nAuthorization: private", ""}, {"", "feature\nAuthorization: private"}, {"", strings.Repeat("x", 16<<10+1)},
	} {
		req := base
		req.APIVersion, req.BetaFeatures = tc.version, tc.betas
		if _, err := MarshalMessagesRequest(req); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unsafe protocol metadata accepted or reflected: %v", err)
		}
	}
	for _, invalid := range []http.Header{
		{"Authorization": {"private"}}, {"Anthropic-Api-Key": {"private"}}, {"Anthropic-New": {"value\nprivate"}},
	} {
		req := base
		req.Headers = invalid
		if _, err := MarshalMessagesRequest(req); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unsafe header accepted or reflected: %v", err)
		}
	}
}

// TestMessagesWireRoundTrip preserves raw block order and authenticated attribution.
// TestMessagesWireRoundTrip 保留原始块顺序与已认证归属。
func TestMessagesWireRoundTrip(t *testing.T) {
	want := runtime.MessagesRequest{Model: "sonnet", PublicModel: "public-test", TenantID: "tenant", KeyID: "key", JSON: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"first"},{"type":"text","text":"second"}]}]}`)}
	data, err := MarshalMessagesRequest(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalMessagesRequest(data)
	if err != nil || got.Model != want.Model || got.PublicModel != want.PublicModel || got.TenantID != want.TenantID || got.KeyID != want.KeyID || !bytes.Equal(got.JSON, want.JSON) {
		t.Fatalf("wire round trip matched=%t,error=%v,want true/nil", bytes.Equal(got.JSON, want.JSON), err)
	}
	event := runtime.MessagesEvent{JSON: json.RawMessage(`{"type":"message_stop"}`)}
	data, err = MarshalMessagesEvent(event)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := UnmarshalMessagesEvent(data)
	if err != nil || !bytes.Equal(decoded.JSON, event.JSON) {
		t.Fatal("event round trip failed")
	}
}

// TestMessagesWireBounds rejects invalid and oversized documents without reflecting them.
// TestMessagesWireBounds 拒绝非法及超限文档，不反射文档内容。
func TestMessagesWireBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"invalid JSON", []byte("private-invalid-input")}, {"oversize", bytes.Repeat([]byte(" "), 1<<20+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := MarshalMessagesRequest(runtime.MessagesRequest{TenantID: "tenant", KeyID: "key", JSON: tc.data}); err == nil {
				t.Fatal("request error=nil,want rejected")
			}
			if _, err := MarshalMessagesEvent(runtime.MessagesEvent{JSON: tc.data}); err == nil {
				t.Fatal("event error=nil,want rejected")
			}
		})
	}
}

func TestNativeWireSizeBoundary(t *testing.T) {
	raw := make([]byte, MaxMessagesJSONBytes+1)
	copy(raw, `{"messages":[]}`)
	for i := len(`{"messages":[]}`); i < len(raw); i++ {
		raw[i] = ' '
	}
	for _, n := range []int{MaxMessagesJSONBytes, MaxMessagesJSONBytes + 1} {
		_, requestErr := MarshalMessagesRequest(runtime.MessagesRequest{TenantID: "tenant", KeyID: "key", Model: "fixture", Native: true, JSON: raw[:n]})
		_, eventErr := MarshalMessagesEvent(runtime.MessagesEvent{JSON: raw[:n]})
		if (requestErr == nil) != (n == MaxMessagesJSONBytes) || (eventErr == nil) != (n == MaxMessagesJSONBytes) {
			t.Fatalf("wrong wire size decision at %d", n)
		}
	}
}
