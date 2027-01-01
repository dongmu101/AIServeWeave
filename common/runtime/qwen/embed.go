package qwen

import (
	"context"

	"github.com/openai/openai-go/v3"

	"AIServeWeave/common/runtime"
)

// maxEmbeddingBatch is how many inputs one embeddings call accepts.
// maxEmbeddingBatch 是一次向量调用接受的输入条数。
const maxEmbeddingBatch = 10

// Embed requests embeddings, splitting a longer input into the provider's
// batches one after another and numbering the results as the caller did.
// A failed batch fails the whole call; the batches before it are still
// billed by the provider.
//
// Embed 请求向量，把较长的输入依次拆成供应商允许的批次，并按调用方的顺序为结果编号。
// 某一批失败则整个调用失败；此前的批次仍由供应商计费。
func (r *Runtime) Embed(ctx context.Context, req runtime.EmbeddingRequest) (runtime.EmbeddingResponse, error) {
	const op = "embed"
	release, err := r.base.BeginRequest(op, req.Model, runtime.CapabilityEmbeddings)
	if err != nil {
		return runtime.EmbeddingResponse{}, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()

	out := runtime.EmbeddingResponse{Model: req.Model, Data: make([]runtime.Embedding, 0, len(req.Input))}
	for start := 0; start < len(req.Input); start += maxEmbeddingBatch {
		batch := req.Input[start:min(start+maxEmbeddingBatch, len(req.Input))]
		params := openai.EmbeddingNewParams{Model: req.Model, Input: openai.EmbeddingNewParamsInputUnion{OfArrayOfStrings: batch}, EncodingFormat: openai.EmbeddingNewParamsEncodingFormatFloat}
		if req.Dimensions != nil {
			params.Dimensions = openai.Int(int64(*req.Dimensions))
		}
		resp, err := r.embeddings.New(ctx, params)
		if err != nil {
			return runtime.EmbeddingResponse{}, r.failure(ctx, op, err)
		}
		if resp == nil || len(resp.Data) != len(batch) {
			return runtime.EmbeddingResponse{}, r.base.Errorf(runtime.ErrorProtocol, op, "the provider did not return one vector per input")
		}
		for _, e := range resp.Data {
			if e.Index < 0 || e.Index >= int64(len(batch)) {
				return runtime.EmbeddingResponse{}, r.base.Errorf(runtime.ErrorProtocol, op, "the provider returned an unknown vector index")
			}
			vector := make([]float32, len(e.Embedding))
			for i, v := range e.Embedding {
				vector[i] = float32(v)
			}
			out.Data = append(out.Data, runtime.Embedding{Index: start + int(e.Index), Vector: vector})
		}
		if resp.Model != "" {
			out.Model = resp.Model
		}
		out.Usage.PromptTokens += int(resp.Usage.PromptTokens)
		out.Usage.TotalTokens += int(resp.Usage.TotalTokens)
	}
	return out, nil
}
