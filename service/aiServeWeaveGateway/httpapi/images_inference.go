package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"AIServeWeave/common/runtime"
)

// inferenceUnsupported names the first field the inference image path cannot
// honour. Its backend takes a prompt, a size hint and (on /v1/images/edits)
// reference images, so every quality and output control is refused by name
// instead of being silently dropped. size is checked by inferenceSize.
//
// inferenceUnsupported 指出推理生图路径无法兑现的第一个字段。它的后端只接受提示词、
// 尺寸提示与（/v1/images/edits 上的）参考图，因此质量和输出控制一律按名字拒绝，而不是
// 静默丢弃。size 由 inferenceSize 检查。
func (req imagesRequest) inferenceUnsupported() string {
	switch {
	case req.N != nil && *req.N != 1:
		return "n"
	case req.ResponseFormat != "" && req.ResponseFormat != "b64_json":
		return "response_format"
	case req.Quality != "" && req.Quality != "auto":
		return "quality"
	case req.Style != "":
		return "style"
	case req.Background != "" && req.Background != "auto":
		return "background"
	case req.OutputFormat != "":
		return "output_format"
	case req.OutputCompression != nil:
		return "output_compression"
	case req.Moderation != "":
		return "moderation"
	case req.PartialImages != nil:
		return "partial_images"
	case req.Stream:
		return "stream"
	}
	return ""
}

// inferenceSize reads a request's size as the hint an image model is given:
// "" for none or "auto", otherwise "<width>x<height>". ok is false for any
// other value.
//
// inferenceSize 把请求的 size 读作交给图像模型的提示：没有或为「auto」时为 ""，否则为
// 「<宽>x<高>」。其他取值时 ok 为 false。
func inferenceSize(size string) (hint string, ok bool) {
	if size == "" || size == "auto" {
		return "", true
	}
	return size, runtime.ValidImageSize(size)
}

// inferenceImages serves POST /v1/images/generations for a model a node
// published as an image model (for example the Codex CLI's codex-image),
// instead of the ComfyUI workflow template. The image is read through a
// bounded buffer and answered as b64_json; the prompt is never logged.
//
// inferenceImages 为某个节点作为图像模型发布的 model（例如 Codex CLI 的
// codex-image）提供 POST /v1/images/generations，而不是走 ComfyUI 工作流模板。
// 图像经有界缓冲读取后以 b64_json 作答；提示词从不写入日志。
func (h *handlers) inferenceImages(w http.ResponseWriter, r *http.Request, req imagesRequest) {
	if strings.TrimSpace(req.Prompt) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "prompt is required")
		return
	}
	if len(req.Prompt) > runtime.MaxImagePromptBytes {
		candidates := h.sched.ImageCandidates(r.Context(), req.Model)
		cliOnly := len(candidates) > 0
		for _, candidate := range candidates {
			cliOnly = cliOnly && runtime.IsManagedCLI(candidate.Kind)
		}
		if cliOnly {
			writeOpenAIError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "image prompt exceeds the CLI size limit")
			return
		}
	}
	if len(req.Prompt) > runtime.MaxImagePromptBytes || !utf8.ValidString(req.Prompt) {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "prompt is too long or not valid UTF-8")
		return
	}
	if field := req.inferenceUnsupported(); field != "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "unsupported_parameter",
			field+" is not supported for model "+req.Model)
		return
	}
	size, ok := inferenceSize(req.Size)
	if !ok {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request",
			fmt.Sprintf("size must be auto or <width>x<height>, each between 1 and %d", runtime.MaxImageSide))
		return
	}
	h.answerInferenceImage(w, r, req.Model, req.Prompt, size, nil)
}

// answerInferenceImage generates one image on an image model and answers
// with it as b64_json. The image is read through a bounded buffer; the
// prompt is never logged.
//
// answerInferenceImage 在图像模型上生成一张图片并以 b64_json 作答。图像经有界缓冲读取；
// 提示词从不写入日志。
func (h *handlers) answerInferenceImage(w http.ResponseWriter, r *http.Request, model, prompt, size string, images []runtime.ImageInput) {
	if model == runtime.APIMartModel {
		invalid := len(images) > 14
		for _, im := range images {
			invalid = invalid || len(im.Data) > runtime.StudioFileLimit
		}
		if invalid {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "this image model accepts at most 14 references of up to 20 MiB each")
			return
		}
	}
	timeout := h.imagesGenerationTimeout
	if len(h.sched.StudioImageCandidates(r.Context(), model)) > 0 && timeout == 120*time.Second {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	identity, _ := IdentityFrom(r.Context())
	meta, stream, candidate, err := h.sched.GenerateImage(ctx, runtime.ImageRequest{
		Model: model, Prompt: prompt, TenantID: identity.TenantID, KeyID: identity.KeyID, Size: size, Images: images,
	})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			writeOpenAIError(w, http.StatusGatewayTimeout, "timeout_error", "timeout",
				"image generation did not finish before the configured timeout")
			return
		}
		handleDispatchError(w, h.logger.With("request_id", requestIDFrom(r.Context()), "model", model), err)
		return
	}
	defer stream.Close()
	// The provider billed the image once it exists, whatever becomes of it.
	// 图像一经生成供应商即计费，无论之后如何。
	h.ledgerImage(r.Context(), candidate, meta.Usage, model)
	if meta.Size <= 0 || meta.Size > MaxImageResponseBytes {
		h.logger.Error("image metadata is out of bounds", slog.String("model", model), slog.Int64("size", meta.Size))
		writeOpenAIError(w, http.StatusBadGateway, "api_error", "response_too_large", "the generated image exceeds this gateway's size limit")
		return
	}
	data := make([]byte, 0, meta.Size)
	for {
		event, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			handleDispatchError(w, h.logger.With("request_id", requestIDFrom(r.Context()), "model", model), err)
			return
		}
		if event.Meta != nil || int64(len(data)+len(event.Data)) > meta.Size {
			h.logger.Error("image stream does not match its metadata", slog.String("model", model))
			writeOpenAIError(w, http.StatusBadGateway, "api_error", "upstream_protocol", "the node returned a malformed image")
			return
		}
		data = append(data, event.Data...)
	}
	if int64(len(data)) != meta.Size {
		h.logger.Error("image stream ended early", slog.String("model", model))
		writeOpenAIError(w, http.StatusBadGateway, "api_error", "upstream_protocol", "the node returned a truncated image")
		return
	}
	h.logger.Info("image generated",
		slog.String("model", model), slog.String("node_id", candidate.NodeID), slog.String("runtime_id", candidate.RuntimeID),
		slog.String("content_type", meta.ContentType), slog.Int("bytes", len(data)), slog.String("request_id", requestIDFrom(r.Context())))

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(imagesResponse{Created: h.clock.Now().Unix(), Data: []imagesDataJSON{{
		B64JSON: base64.StdEncoding.EncodeToString(data), RevisedPrompt: meta.RevisedPrompt,
	}}})
}
