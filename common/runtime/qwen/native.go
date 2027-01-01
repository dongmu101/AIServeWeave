package qwen

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"AIServeWeave/common/runtime"
)

// Paths of the native APIs, below the host root.
// 原生接口的路径，位于主机根地址之下。
const (
	rerankPath = "/compatible-api/v1/reranks"
	imagePath  = "/api/v1/services/aigc/multimodal-generation/generation"
	videoPath  = "/api/v1/services/aigc/video-generation/video-synthesis"
	tasksPath  = "/api/v1/tasks/"
)

// native sends one JSON request to the provider's own API and decodes the
// answer into out. It shares the SDK calls' client, key, limits and error
// mapping. It never retries.
//
// native 向供应商自有接口发送一次 JSON 请求，并把答复解码到 out。它与 SDK 调用共用客户端、
// Key、上限与错误映射，从不重试。
func (r *Runtime) native(ctx context.Context, operation, method, path string, async bool, body, out any) error {
	if r.root == "" {
		return r.base.Errorf(runtime.ErrorCapability, operation, "the configured base_url does not end in %s, so the native API address is unknown", compatiblePath)
	}
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return r.base.Errorf(runtime.ErrorInvalidConfig, operation, "the request could not be encoded")
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.root+path, payload)
	if err != nil {
		return r.base.Errorf(runtime.ErrorInvalidConfig, operation, "the request could not be built")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if r.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.cfg.APIKey)
	}
	if async {
		req.Header.Set("X-DashScope-Async", "enable")
	}
	for name, value := range r.cfg.Headers {
		req.Header.Set(name, value)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return r.failure(ctx, operation, err)
	}
	if resp, err = r.checked(resp); err != nil {
		return r.failure(ctx, operation, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return r.failure(ctx, operation, err)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return r.base.Errorf(runtime.ErrorProtocol, operation, "the provider's answer is not the documented JSON")
	}
	return nil
}

// Rerank scores req.Documents against req.Query. Only the models Discover
// published for it pass the gate.
//
// Rerank 把 req.Documents 相对 req.Query 打分。只有 Discover 为此发布的模型能通过门禁。
func (r *Runtime) Rerank(ctx context.Context, req runtime.RerankRequest) (runtime.RerankResponse, error) {
	const op = "rerank"
	release, err := r.base.BeginRequest(op, req.Model, runtime.CapabilityRerank)
	if err != nil {
		return runtime.RerankResponse{}, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()

	body := struct {
		Model     string   `json:"model"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopN      *int     `json:"top_n,omitempty"`
	}{req.Model, req.Query, req.Documents, req.TopN}
	var resp struct {
		Model   string `json:"model"`
		Results []struct {
			Index int     `json:"index"`
			Score float64 `json:"relevance_score"`
		} `json:"results"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := r.native(ctx, op, http.MethodPost, rerankPath, false, body, &resp); err != nil {
		return runtime.RerankResponse{}, err
	}
	// Every token of a rerank is input: it generates none.
	// 重排的全部 token 都是输入：它不生成 token。
	out := runtime.RerankResponse{Model: resp.Model, Usage: runtime.Usage{PromptTokens: resp.Usage.TotalTokens, TotalTokens: resp.Usage.TotalTokens}}
	if out.Model == "" {
		out.Model = req.Model
	}
	for _, result := range resp.Results {
		if result.Index < 0 || result.Index >= len(req.Documents) {
			return runtime.RerankResponse{}, r.base.Errorf(runtime.ErrorProtocol, op, "the provider scored a document that was not sent")
		}
		out.Results = append(out.Results, runtime.RerankResult{Index: result.Index, Score: result.Score})
	}
	return out, nil
}
