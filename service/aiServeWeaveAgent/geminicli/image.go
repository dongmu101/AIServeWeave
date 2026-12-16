package geminicli

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// GenerateImage calls generate_image once and returns bounded image chunks.
// GenerateImage 只调用一次 generate_image，并返回有大小限制的图像分块。
func (r *Runtime) GenerateImage(parent context.Context, req runtime.ImageRequest) (runtime.Stream[runtime.ImageEvent], error) {
	// Reference images need image_edit, which this runtime never publishes,
	// so the Gateway should never send them; refuse rather than drop them.
	// 参考图需要 image_edit，本运行时从不发布它，Gateway 本不应发来；拒绝而不是丢弃。
	if req.Model != ImageModelID || len(req.Images) > 0 {
		return nil, r.wrap("image_generate", runtime.ErrCapabilityUnsupported)
	}
	if len(req.Prompt) > runtime.MaxImagePromptBytes {
		return nil, r.wrap("image_generate", cliprocess.ErrRequestTooLarge)
	}
	if strings.TrimSpace(req.Prompt) == "" || !utf8.ValidString(req.Prompt) {
		return nil, &runtime.RuntimeError{Code: runtime.ErrorInvalidConfig, RuntimeID: r.cfg.ID, Kind: runtime.KindGeminiCLI, Operation: "image_generate", Message: "image prompt must be non-empty UTF-8 within the byte limit"}
	}
	if !runtime.ValidImageSize(req.Size) {
		return nil, &runtime.RuntimeError{Code: runtime.ErrorInvalidConfig, RuntimeID: r.cfg.ID, Kind: runtime.KindGeminiCLI, Operation: "image_generate", Message: "image size must be empty or <width>x<height>"}
	}
	// The extension cannot choose an output size, so the size is only a hint
	// in the prompt.
	// 扩展无法选择输出尺寸，因此尺寸只作为提示词中的提示。
	prompt := req.Prompt
	if hint := runtime.ImageSizeHint(req.Size); hint != "" {
		prompt += "\n\n" + hint
	}
	if len(prompt) > runtime.MaxImagePromptBytes {
		return nil, r.wrap("image_generate", cliprocess.ErrRequestTooLarge)
	}
	if wait := r.cooldown(false); wait > 0 {
		return nil, &runtime.RuntimeError{Code: runtime.ErrorRateLimited, RuntimeID: r.cfg.ID, Kind: runtime.KindGeminiCLI, Operation: "image_generate", StatusCode: 429, RetryAfter: wait, Message: string(runtime.QuotaBackoff)}
	}
	started := r.clock.Now()
	release, err := r.limiter.Acquire()
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, finish, err := r.operation(parent, r.cfg.RequestTimeout)
	if err != nil {
		return nil, r.wrap("image_generate", err)
	}
	defer finish()
	var data []byte
	var contentType string
	round := cliphase.NewRound(r.clock)
	round.HistoryBytes, round.Tools = len(prompt), 1
	err = r.withServer(ctx, func(p *protocol, dir string) error {
		round.Mark(cliphase.ProcessStarted)
		if err := p.initialize(); err != nil {
			return err
		}
		round.Mark(cliphase.CLIReady)
		var result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		args := map[string]any{"prompt": prompt, "outputCount": 1, "format": "separate", "preview": false, "noPreview": true}
		if err := p.request(3, "tools/call", map[string]any{"name": "generate_image", "arguments": args}, &result); err != nil {
			return err
		}
		round.Mark(cliphase.FirstEvent)
		if result.IsError {
			for _, item := range result.Content {
				if err := upstreamError(item.Text); err != errUpstream {
					return err
				}
			}
			return errUpstream
		}
		// No file path from the MCP response is ever opened. Reap before inspecting output.
		// 从不打开 MCP 响应提供的文件路径；检查输出前先回收进程。
		p.reap()
		var err error
		data, contentType, err = readImage(dir)
		return err
	})
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	err = r.wrap("image_generate", err)
	if err == nil {
		round.Mark(cliphase.Done)
		round.Images = 1
		round.ImageBytes = len(data)
	}
	round.Log(ctx, r.logger, "Gemini image round finished", r.cfg.ID, runtime.KindGeminiCLI, ImageModelID, "image", err)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if !started.Before(r.until) {
		r.backoff = 0
	}
	r.mu.Unlock()
	return &imageStream{meta: runtime.ImageMeta{ContentType: contentType, Size: int64(len(data))}, data: data}, nil
}

func readImage(dir string) ([]byte, string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", errProtocol
	}
	defer root.Close()
	info, err := root.Lstat("nanobanana-output")
	if err != nil || !info.IsDir() {
		return nil, "", errProtocol
	}
	out, err := root.Open("nanobanana-output")
	if err != nil {
		return nil, "", errProtocol
	}
	defer out.Close()
	entries, err := out.ReadDir(2)
	if (err != nil && err != io.EOF) || len(entries) != 1 || !entries[0].Type().IsRegular() {
		return nil, "", errProtocol
	}
	f, err := root.Open("nanobanana-output/" + entries[0].Name())
	if err != nil {
		return nil, "", errProtocol
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > runtime.MaxImageBytes {
		return nil, "", errProtocol
	}
	data, err := io.ReadAll(io.LimitReader(f, runtime.MaxImageBytes+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, "", errProtocol
	}
	contentType := http.DetectContentType(data)
	switch contentType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return data, contentType, nil
	default:
		return nil, "", errProtocol
	}
}

type imageStream struct {
	mu                          sync.Mutex
	meta                        runtime.ImageMeta
	data                        []byte
	offset                      int
	sentMeta, committed, closed bool
}

func (s *imageStream) Recv() (runtime.ImageEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return runtime.ImageEvent{}, runtime.ErrStreamClosed
	}
	s.committed = true
	if !s.sentMeta {
		s.sentMeta = true
		meta := s.meta
		return runtime.ImageEvent{Meta: &meta}, nil
	}
	if s.offset >= len(s.data) {
		s.data = nil
		return runtime.ImageEvent{}, io.EOF
	}
	end := min(s.offset+runtime.MaxImageChunkBytes, len(s.data))
	chunk := s.data[s.offset:end]
	s.offset = end
	return runtime.ImageEvent{Data: chunk}, nil
}
func (s *imageStream) Committed() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.committed }
func (s *imageStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.data = nil
	return nil
}
