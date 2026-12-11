package controlplaneclient_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"AIServeWeave/service/aiServeWeaveGateway/controlplaneclient"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
)

func TestPushRequestLogsPostsTheBatchAndAuthenticates(t *testing.T) {
	var gotAuth string
	var gotBody struct {
		Records []struct {
			RequestID string `json:"request_id"`
		} `json:"records"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/internal/v1/requestlogs" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s, want POST /internal/v1/requestlogs", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]int{"accepted": 1})
	}))
	defer server.Close()

	client, err := controlplaneclient.NewRequestLogsClient(controlplaneclient.RequestLogsClientConfig{Endpoint: server.URL, Token: "internal-secret"})
	if err != nil {
		t.Fatalf("NewRequestLogsClient() error = %v, want nil", err)
	}
	err = client.PushRequestLogs(context.Background(), []httpapi.RequestLogRecord{
		{RequestID: "req_1", TenantID: "tnt_1", Endpoint: "chat", StatusCode: 200, Outcome: "ok", DurationMS: 5, CreatedAt: time.Now()},
	})
	if err != nil {
		t.Fatalf("PushRequestLogs() error = %v, want nil", err)
	}
	if gotAuth != "Bearer internal-secret" {
		t.Errorf("Authorization header = %q, want %q", gotAuth, "Bearer internal-secret")
	}
	if len(gotBody.Records) != 1 || gotBody.Records[0].RequestID != "req_1" {
		t.Errorf("posted body records = %+v, want one record with request_id req_1", gotBody.Records)
	}
}

func TestPushRequestLogsOfAnEmptyBatchDoesNotCallTheServer(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer server.Close()
	client, _ := controlplaneclient.NewRequestLogsClient(controlplaneclient.RequestLogsClientConfig{Endpoint: server.URL, Token: "t"})
	if err := client.PushRequestLogs(context.Background(), nil); err != nil {
		t.Fatalf("PushRequestLogs(nil) error = %v, want nil", err)
	}
	if called {
		t.Fatal("PushRequestLogs(nil) reached the server, want it to short-circuit on an empty batch")
	}
}

// JSON-escaped model names can make a full batch exceed the control plane's body limit.
// 模型名经 JSON 转义后，满批记录可能超过控制面的请求体上限。
func TestPushRequestLogsMaxBatchFitsTheControlPlanesBodyLimit(t *testing.T) {
	// controlPlaneMaxRequestLogsBodyBytes mirrors the control plane's
	// handler.MaxRequestLogsBodyBytes. It is duplicated here, not imported,
	// because the Gateway and the control plane are separate services talking
	// over HTTP, not a shared Go package — there is no shared
	// contract package. Keep the two in step by hand.
	//
	// controlPlaneMaxRequestLogsBodyBytes 对应控制面的
	// handler.MaxRequestLogsBodyBytes。它在这里是重复定义而不是导入，因为
	// Gateway 与控制面是通过 HTTP 对话的两个独立服务，而不是共享的 Go 包——两者没有
	// 共享的契约包。这两处需要手动保持一致。
	const controlPlaneMaxRequestLogsBodyBytes = 256 << 10

	model := strings.Repeat("<", 128)
	var gotIDs []string
	var posts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		if r.ContentLength > controlPlaneMaxRequestLogsBodyBytes {
			t.Errorf("posted %d bytes, want at most %d", r.ContentLength, controlPlaneMaxRequestLogsBodyBytes)
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		var body struct {
			Records []struct {
				RequestID string `json:"request_id"`
				Model     string `json:"model"`
			} `json:"records"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("reading the request body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, record := range body.Records {
			gotIDs = append(gotIDs, record.RequestID)
			if record.Model != model {
				t.Errorf("model = %q, want %q", record.Model, model)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]int{"accepted": len(body.Records)})
	}))
	defer server.Close()

	client, err := controlplaneclient.NewRequestLogsClient(controlplaneclient.RequestLogsClientConfig{Endpoint: server.URL, Token: testToken})
	if err != nil {
		t.Fatalf("NewRequestLogsClient() error = %v, want nil", err)
	}

	// Field sizes mirror the reviewer's realistic worst case: a 32-hex
	// request_id, a "tnt_xxxxxxxx" tenant id, an "aisw-xxxxxxxx" key display,
	// the longest built-in endpoint and outcome values, and an RFC3339Nano
	// timestamp.
	//
	// 字段大小对照评审所用的真实最坏情形：32 位十六进制 request_id、
	// "tnt_xxxxxxxx" 形式的租户 id、"aisw-xxxxxxxx" 形式的 key 展示形式、
	// 最长的内置 endpoint 与 outcome 取值，以及一个 RFC3339Nano 时间戳。
	now := time.Now()
	records := make([]httpapi.RequestLogRecord, httpapi.DefaultRequestLogBatchSize)
	for i := range records {
		records[i] = httpapi.RequestLogRecord{
			RequestID:  fmt.Sprintf("%032x", i),
			TenantID:   fmt.Sprintf("tnt_%08x", i),
			KeyDisplay: fmt.Sprintf("aisw-%08x", i),
			Endpoint:   "embeddings",
			StatusCode: 200,
			Outcome:    "ok",
			DurationMS: 123456,
			CreatedAt:  now,
			Model:      model,
		}
	}
	if err := client.PushRequestLogs(context.Background(), records); err != nil {
		t.Fatalf("PushRequestLogs() error = %v, want nil", err)
	}

	if posts < 2 || len(gotIDs) != len(records) {
		t.Fatalf("posted %d records in %d requests, want all %d records in multiple requests", len(gotIDs), posts, len(records))
	}
	for i, id := range gotIDs {
		if id != records[i].RequestID {
			t.Fatalf("record %d has ID %q, want %q", i, id, records[i].RequestID)
		}
	}
}

func TestNewRequestLogsClientRejectsAMisconfiguredEndpointOrToken(t *testing.T) {
	tests := []struct {
		name string
		cfg  controlplaneclient.RequestLogsClientConfig
	}{
		{"no endpoint", controlplaneclient.RequestLogsClientConfig{Token: testToken}},
		{"endpoint without a scheme", controlplaneclient.RequestLogsClientConfig{Endpoint: "127.0.0.1:8090", Token: testToken}},
		{"no token", controlplaneclient.RequestLogsClientConfig{Endpoint: "http://127.0.0.1:8090"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := controlplaneclient.NewRequestLogsClient(tt.cfg); err == nil {
				t.Error("NewRequestLogsClient() = nil error, want a validation failure caught at startup rather than on the first push")
			}
		})
	}
}
