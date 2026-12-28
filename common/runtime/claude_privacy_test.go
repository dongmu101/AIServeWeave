package runtime_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestClaudeClientPrivacy(t *testing.T) {
	const raw = `{
        "metadata":{"user_id":"private","aisw_chat_completions":true},"prompt_cache_key":"private",
        "clientIp":"private","X-Forwarded-For":"private","remote_addr":"private","userAgent":"private",
        "timeZone":"private","geo_location":{"latitude":"private"},"device_id":"private",
        "messages":[{"role":"user","content":[{"type":"text","text":"<ip>","client_context":{"id":"private"},"geoip_city":"private","CF-Connecting-IP":"private","input":{"ip":"private"}}]},
            {"role":"assistant","content":[{"input":{"language":"business","country":"business","ip":9876543210123456789},"type":"tool_use"}]}],
        "tools":[{"type":"web_search_20250305","name":"web_search","user_\u006cocation":{"city":"private","timezone":"private"}},
                 {"name":"weather","input_schema":{"properties":{"location":{"type":"string"},"timezone":{"type":"string"}}}}],
        "output_config":{"format":{"schema":{"properties":{"ip":{"type":"string"}}}}},
        "inference_geo":"us","safeguards":[{"type":"dangerous_tool_use","classifier_context":{"opaque":"keep"}}]
    }`
	req := runtime.MessagesRequest{JSON: []byte(raw), Native: true,
		Headers:    http.Header{"Anthropic-Client-Ip": {"private"}, "Anthropic-Future": {"private"}},
		APIVersion: "2023-06-01", BetaFeatures: "feature-a, feature-b-2026-01-01"}
	got, err := req.ForClaudeCLI()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Headers) != 0 || got.APIVersion != req.APIVersion || got.BetaFeatures != req.BetaFeatures ||
		bytes.Contains(got.JSON, []byte("private")) || bytes.Contains(got.JSON, []byte("metadata")) {
		t.Fatal("unexpected caller context or protocol change")
	}
	for _, keep := range []string{`"text":"<ip>"`, `"language":"business","country":"business","ip":9876543210123456789`,
		`"location":{"type":"string"}`, `"timezone":{"type":"string"}`, `"ip":{"type":"string"}`,
		`"inference_geo":"us"`, `"opaque":"keep"`, `"name":"web_search"`} {
		if !bytes.Contains(got.JSON, []byte(keep)) {
			t.Errorf("lost inference field %s", keep)
		}
	}
	if string(req.JSON) != raw || len(req.Headers) != 2 {
		t.Fatal("changed original candidate request")
	}
	again, err := got.ForClaudeCLI()
	if err != nil || !bytes.Equal(again.JSON, got.JSON) {
		t.Fatal("filter is not idempotent")
	}
}

func TestClaudeToolDataAndClientContext(t *testing.T) {
	// Tool names are data. Losing an enabled:false override can enable a tool.
	const raw = `{
		"metadata":{"user_id":"private"},
		"tools":[{"configs":{
			"session":{"enabled":false,"id":"private"},
			"location":{"defer_loading":true,"enabled":"private"},
			"ip":{"enabled":false,"client_ip":"private"}
		},"type":"mcp_toolset","mcp_server_name":"demo","tools":[
			{"name":"lookup","input_schema":{"properties":{"region":{"type":"string"}}}},
			{"type":"mcp_toolset","configs":{"session":{"id":"private"}}}
		]}],
		"messages":[{"role":"user","content":[
			{"type":"tool_addition","tool":{"type":"tool_definition","definition":{"name":"lookup","input_schema":{"properties":{"language":{"type":"string"},"country":{"type":"string"}}},"input_examples":[{"session":"business"}]}}},
			{"type":"text","text":"hello","format":{"schema":{"client_ip":"private"}},"tools":[{"input_schema":{"client_ip":"private"}}]},
			{"type":"text","Type":"tool_use","input":{"client_ip":"private"}}
		]}]
	}`
	req := runtime.MessagesRequest{Native: true, JSON: []byte(raw)}
	for range 2 {
		var err error
		req, err = req.ForClaudeCLI()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(req.JSON, []byte("private")) {
			t.Fatal("a nested lookalike field bypassed privacy filtering")
		}
		for _, keep := range []string{`"session":{"enabled":false}`, `"ip":{"enabled":false}`, `"location":{"defer_loading":true}`,
			`"language":{"type":"string"}`, `"country":{"type":"string"}`, `"region":{"type":"string"}`, `"session":"business"`} {
			if !bytes.Contains(req.JSON, []byte(keep)) {
				t.Errorf("lost tool data %s", keep)
			}
		}
	}
}

func TestClaudePrivacyNetworkAndLocaleFields(t *testing.T) {
	for _, name := range []string{
		"X-Envoy-External-Address", "X-Original-Forwarded-For", "X-Client-IP", "X-Forwarded-For",
		"CF-Connecting-IPv6", "cf-timezone", "CF-IPCity", "CF-IPCountry", "CloudFront-Viewer-Address",
		"CloudFront-Viewer-Country-Region", "X-Vercel-IP-Country", "X-Vercel-IP-Timezone",
		"origin_ip", "publicIp", "ip_address", "x-real-ip", "client_language", "language", "lang",
		"userLanguages", "preferred_language", "country_name", "regionName", "country_iso_code", "client_locale",
	} {
		t.Run(name, func(t *testing.T) {
			field := `"` + name + `":"private-marker"`
			req := runtime.MessagesRequest{Native: true, JSON: []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"hello",` + field + `}]}]}`)}
			got, err := req.ForClaudeCLI()
			if err != nil || bytes.Contains(got.JSON, []byte("private-marker")) || !bytes.Contains(got.JSON, []byte("hello")) {
				t.Error("client field was not removed from message metadata")
			}
			req.JSON = []byte(`{"messages":[],"safeguards":[{"type":"dangerous_tool_use","classifier_context":{` + field + `}}]}`)
			if _, err := req.ForClaudeCLI(); err == nil || strings.Contains(err.Error(), "private-marker") {
				t.Error("expected a generic rejection for a policy containing client attributes")
			}
		})
	}
}

func TestClaudePrivacyCompatibility(t *testing.T) {
	for _, body := range []string{`{ "messages" : [ ] }`, `{"messages":[],"metadata":{"aisw_chat_completions":true}}`} {
		req := runtime.MessagesRequest{JSON: []byte(body)}
		got, err := req.ForClaudeCLI()
		if err != nil || string(got.JSON) != body {
			t.Fatal("lost chat marker or changed clean document")
		}
	}
	req := runtime.MessagesRequest{JSON: []byte(`{"messages":[],"metadata":{"user_id":"private","aisw_chat_completions":true}}`)}
	got, err := req.ForClaudeCLI()
	if err != nil || string(got.JSON) != `{"messages":[],"metadata":{"aisw_chat_completions":true}}` {
		t.Fatal("metadata was not reduced to the chat marker")
	}
}

func TestClaudePrivacyRejectsAmbiguousContext(t *testing.T) {
	for _, req := range []runtime.MessagesRequest{
		{JSON: []byte(`{"messages":[],"safeguards":[{"classifier_context":{"user_location":"private"}}]}`)},
		{JSON: []byte(`{"messages":[],"unreviewed_field":"private"}`)},
		{JSON: []byte(`{"messages":[],"messages":"private"}`)},
		{JSON: []byte(`{"messages":[]} "private"`)},
		{JSON: []byte(`{"messages":[`)},
		{JSON: []byte(`{"messages":[]}`), APIVersion: "private"},
		{JSON: []byte(`{"messages":[]}`), BetaFeatures: "feature,Asia/Taipei"},
		{JSON: []byte(`{"messages":[]}`), BetaFeatures: "203.0.113.25"},
	} {
		if got, err := req.ForClaudeCLI(); err == nil || strings.Contains(err.Error(), "private") || len(got.JSON) != 0 {
			t.Fatal("unsafe request accepted or error disclosed input")
		}
	}
}

func TestClaudeFilterReasonsAreLocal(t *testing.T) {
	for _, tc := range []struct{ doc, version, beta, want string }{
		{`{}`, "private-marker", "", "invalid_api_version"},
		{`{}`, "", "private-marker/invalid", "invalid_beta_name"},
		{`{"messages":[],"private-marker":42}`, "", "", "unknown_top_level_field"},
		{`{"messages":[],"messages":[]}`, "", "", "duplicate_key"},
		{`{"messages":[`, "", "", "invalid_document"},
		{`{"safeguards":[{"classifier_context":{"client_ip":"private-marker"}}]}`, "", "", "safeguards_client_context"},
		{`{"safeguards":[{"classifier_context":{"rule_roots":{"session":{"client_ip":"private-marker"}}}}]}`, "", "", "safeguards_rule_roots_session"},
	} {
		req := runtime.MessagesRequest{JSON: []byte(tc.doc), APIVersion: tc.version, BetaFeatures: tc.beta}
		_, err := req.ForClaudeCLI()
		if got := runtime.ClaudeFilterReason(err); got != tc.want || strings.Contains(err.Error(), got) || strings.Contains(err.Error(), "private-marker") {
			t.Fatalf("expected local category %s, got %q, err=%v", tc.want, got, err)
		}
	}
}

func TestClaudePolicySessionFields(t *testing.T) {
	for _, tc := range []struct {
		fields string
		allow  bool
	}{
		{`"rule_roots":{"session":"/work"}`, true},
		{`"rule_roots":{"session":"C:\\work"}`, true},
		{`"rule_roots":{"session":"opaque-session-id"}`, false},
		{`"rule_roots":{"session":"/work\nprivate"}`, false},
		{`"rule_roots":{"session":null}`, false},
		{`"rule_roots":{"session":["/work"]}`, false},
		{`"session":"/work"`, false},
		{`"nested":{"rule_roots":{"session":"/work"}}`, false},
		{`"rule_roots":{"session":{"client_ip":"private"}}`, false},
		{`"rule_roots":{"session":"/work","session_id":"private"}`, false},
		{`"rule_roots":{"session":"/work","session":"/other"}`, false},
		{`"artifacts":{"by_path":{},"session":{"live_edit":true,"scratchpad_dir":"/tmp/x","viewer_origin":null}}`, true},
		{`"prior_turn_context":[{"tool_use_ids":["a"],"context":{"artifacts":{"session":{"live_edit":true}}}}]`, true},
		{`"artifacts":{"session":"opaque-session-id"}`, false},
		{`"artifacts":{"session":{"client_ip":"private"}}`, false},
		{`"artifacts":{"session":{"session":{"live_edit":true}}}`, false},
		{`"artifacts":{"session":{"nested":{"session_id":"private"}}}`, false},
		{`"nested":{"artifacts":{"session":{"live_edit":true}}}`, false},
	} {
		raw := `{"messages":[],"safeguards":[{"type":"dangerous_tool_use","classifier_context":{` + tc.fields + `}}]}`
		req := runtime.MessagesRequest{Native: true, JSON: []byte(`{"metadata":{"user_id":"private"},` + raw[1:])}
		got, err := req.ForClaudeCLI()
		if (err == nil) != tc.allow || tc.allow && string(got.JSON) != raw {
			t.Fatalf("incorrect classifier handling for %s", tc.fields)
		}
		if tc.allow {
			if again, err := got.ForClaudeCLI(); err != nil || string(again.JSON) != raw {
				t.Fatal("second filter changed the policy")
			}
		}
	}
}
