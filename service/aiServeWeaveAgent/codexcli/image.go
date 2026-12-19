package codexcli

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// ImageModelID is the one image model this adapter publishes. Codex's
// built-in image tool does not let a caller choose the upstream image model,
// so the ID deliberately names no model version.
//
// ImageModelID 是本适配器发布的唯一图像模型。Codex 内置生图工具不允许调用方
// 选择上游图像模型，因此这个 ID 刻意不标注任何模型版本。
const ImageModelID = "codex-image"

// ImageModelName is the label shown for ImageModelID; requests still use the ID.
// ImageModelName 是 ImageModelID 的显示名称；请求仍使用 ID。
const ImageModelName = "GPT Image"

// maxImageFrameBytes bounds the one frame that carries a finished image as
// base64, sized for runtime.MaxImageBytes after base64 inflation.
// maxImageFrameBytes 限制携带 base64 成品图像的那一帧，按 runtime.MaxImageBytes
// 经 base64 膨胀后的大小设定。
const maxImageFrameBytes = 48 << 20

var errRateLimited = errors.New("codexcli: account image generation limit reached")
var errNoImage = errors.New("codexcli: turn finished without an image")

const imageBaseInstructions = "You generate images for a remote client. Use the image generation tool to create exactly one image matching the user's description. Do not ask questions. Do not call any other tool. Never execute commands or access any file other than the reference images attached to the user's message."

// imageDeveloperInstructions keeps the turn to one image and tells the model
// how to treat the optional reference images and size request.
// imageDeveloperInstructions 把回合限制为一张图，并说明如何对待可选的参考图与尺寸要求。
const imageDeveloperInstructions = "Generate exactly one image, then stop. When the user attaches images, use them as references for the image you generate. Follow any output size or aspect ratio the user asks for."

// referenceImageDir is the subdirectory of the process's private directory
// that holds the reference images written for one request.
// referenceImageDir 是进程私有目录下存放本次请求参考图的子目录。
const referenceImageDir = "reference-images"

// referenceImageExtensions names reference image files by their detected
// type; it covers exactly runtime.ValidImageInputs' formats.
// referenceImageExtensions 按判定出的类型为参考图文件命名扩展名，恰好覆盖
// runtime.ValidImageInputs 接受的格式。
var referenceImageExtensions = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "image/gif": ".gif"}

// imageContentTypes is the closed set of formats this adapter returns.
// imageContentTypes 是本适配器返回的封闭格式集合。
var imageContentTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}

type generatedImage struct {
	data          []byte
	contentType   string
	revisedPrompt string
	threadID      string
}

// GenerateImage runs one isolated image generation turn and returns the
// finished image as a bounded event stream. The CLI process is reaped and
// its saved copy deleted before the first event is available.
//
// GenerateImage 执行一次隔离的生图回合，并以有界事件流返回成品图像。第一个事件
// 可读之前，CLI 进程已被回收，其保存的副本也已删除。
func (r *Runtime) GenerateImage(parent context.Context, req runtime.ImageRequest) (runtime.Stream[runtime.ImageEvent], error) {
	if req.Model != ImageModelID {
		return nil, r.wrap("image_generate", errUnsupported)
	}
	if len(req.Prompt) > runtime.MaxImagePromptBytes {
		return nil, r.wrap("image_generate", cliprocess.ErrRequestTooLarge)
	}
	if strings.TrimSpace(req.Prompt) == "" || !utf8.ValidString(req.Prompt) ||
		!runtime.ValidImageSize(req.Size) || !runtime.ValidImageInputs(req.Images) {
		return nil, r.wrap("image_generate", ErrConfig)
	}
	text := req.Prompt
	if hint := runtime.ImageSizeHint(req.Size); hint != "" {
		text += "\n\n" + hint
	}
	if len(text) > runtime.MaxImagePromptBytes {
		return nil, r.wrap("image_generate", cliprocess.ErrRequestTooLarge)
	}
	if held := cliprocess.Held(r.deps, runtime.KindCodex, r.cfg.ID, req.Model, "image_generate"); held != nil {
		return nil, held
	}
	release, err := r.limiter.Acquire()
	if err != nil {
		return nil, err
	}
	defer release()
	// No idle deadline: the image tool is silent for tens of seconds by design.
	// 不设空闲期限：生图工具按设计会静默数十秒。
	ctx, finish, touch, err := r.operation(parent, r.cfg.RequestTimeout, 0)
	if err != nil {
		return nil, err
	}
	defer finish()
	started := r.deps.Clock.Now()
	var image generatedImage
	round := cliphase.NewRound(r.deps.Clock)
	round.HistoryBytes, round.Images = len(text), len(req.Images)
	for _, img := range req.Images {
		round.ImageBytes += len(img.Data)
	}
	err = startServer(ctx, r.executable, r.env, true, false, round.Timeline, func(p *protocol, dir string) error {
		defer func() { round.Retries = p.retries }()
		p.activity = touch
		// The files live in the process's private directory, which
		// startServer removes once the process has been reaped.
		// 文件位于进程的私有目录中，startServer 在回收进程后删除该目录。
		references, err := writeReferenceImages(dir, req.Images)
		if err != nil {
			return err
		}
		var runErr error
		image, runErr = runImage(p, dir, text, references, accountInstructions(r.env))
		if runErr == nil {
			round.Mark(cliphase.FirstEvent)
		}
		return runErr
	})
	removeSavedImages(r.env, image.threadID)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, errFinished) {
		err = cause
	}
	scope := "image"
	if errors.Is(err, errQuotaExhausted) {
		scope = "account"
	}
	err = r.wrap("image_generate", err)
	if err == nil {
		round.Mark(cliphase.Done)
	}
	round.Log(ctx, r.deps.Logger, "Codex image round finished", r.cfg.ID, runtime.KindCodex, ImageModelID, scope, err)
	if err != nil {
		return nil, err
	}
	cliprocess.Succeeded(r.deps, r.cfg.ID, ImageModelID, started)
	meta := runtime.ImageMeta{ContentType: image.contentType, Size: int64(len(image.data)), RevisedPrompt: image.revisedPrompt}
	return &imageStream{meta: &meta, data: image.data}, nil
}

// referenceImage is one reference image as written for app-server: its
// absolute path and the lowercase hex SHA-256 of its bytes.
// referenceImage 是写给 app-server 的一张参考图：绝对路径及其字节的小写十六进制 SHA-256。
type referenceImage struct {
	path, sha256 string
}

// writeReferenceImages writes each reference image into a fresh
// subdirectory of dir under a name made only of its position and detected
// type, and returns them in order.
//
// writeReferenceImages 把每张参考图写入 dir 下新建的子目录，文件名只由序号与判定出的
// 类型组成，并按顺序返回。
func writeReferenceImages(dir string, images []runtime.ImageInput) ([]referenceImage, error) {
	if len(images) == 0 {
		return nil, nil
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, ErrProcess
	}
	root = filepath.Join(root, referenceImageDir)
	if err := os.Mkdir(root, 0o700); err != nil {
		return nil, ErrProcess
	}
	references := make([]referenceImage, 0, len(images))
	for i, image := range images {
		ext, ok := referenceImageExtensions[image.ContentType]
		if !ok {
			return nil, ErrProtocol
		}
		path := filepath.Join(root, fmt.Sprintf("reference-%02d%s", i+1, ext))
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, ErrProcess
		}
		_, err = f.Write(image.Data)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, ErrProcess
		}
		sum := sha256.Sum256(image.Data)
		references = append(references, referenceImage{path: path, sha256: hex.EncodeToString(sum[:])})
	}
	return references, nil
}

// imageTurnInput is turn/start's input: the reference images first, in
// order, then the text. Putting the images before the words that refer to
// them is how Codex's own `codex exec --image` orders a turn, and the usual
// guidance for multimodal prompts.
//
// imageTurnInput 是 turn/start 的 input：先按顺序放参考图，再放文本。图片放在引用它们
// 的文字之前，与 Codex 自己的 `codex exec --image` 的回合顺序一致，也是多模态提示词的
// 常见做法。
func imageTurnInput(text string, references []referenceImage) []any {
	input := make([]any, 0, len(references)+1)
	for _, reference := range references {
		input = append(input, map[string]string{"type": "localImage", "path": reference.path})
	}
	return append(input, map[string]string{"type": "text", "text": text})
}

// reportedInputImage is one entry of an imageGeneration item's inputImages.
// reportedInputImage 是 imageGeneration 条目 inputImages 中的一项。
type reportedInputImage struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// checkInputImages verifies that every local file the image tool reports
// having read has the content of one of the reference images written for
// this request. It compares the SHA-256, not the path, whose exact form
// the CLI does not promise: a different file has a different digest, and
// a file with identical bytes leaks nothing. A missing or malformed digest
// fails. Older CLIs omit the field, which is accepted; a report that names
// only some of the references is accepted too.
//
// checkInputImages 校验生图工具报告读取过的每个本地文件，其内容都是本次请求写入的某张
// 参考图。比对的是 SHA-256 而不是路径，因为 CLI 不保证路径的具体形式：别的文件摘要不同，
// 字节完全相同的文件则不泄露任何内容。摘要缺失或格式不对即失败。旧版 CLI 不带该字段，
// 此时放行；只报告了部分参考图同样放行。
func checkInputImages(reported []reportedInputImage, references []referenceImage) error {
	for _, input := range reported {
		allowed := false
		if input.Path != "" && validSHA256(input.SHA256) {
			for _, reference := range references {
				if input.SHA256 == reference.sha256 {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			return ErrIsolation
		}
	}
	return nil
}

// validSHA256 accepts exactly 64 lowercase hex digits.
// validSHA256 只接受恰好 64 位小写十六进制数字。
func validSHA256(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return false
		}
	}
	return true
}

// runImage drives one image turn and stops at the first finished image.
// references are the reference images as written, in order.
//
// runImage 驱动一次生图回合，在第一张完成的图像处停止。references 是按顺序写入的参考图。
func runImage(p *protocol, dir, text string, references []referenceImage, instructions []string) (generatedImage, error) {
	var out generatedImage
	if err := initializeServer(p); err != nil {
		return out, err
	}
	var caps struct {
		ImageGeneration bool `json:"imageGeneration"`
	}
	if err := p.request(3, "modelProvider/capabilities/read", map[string]any{}, &caps); err != nil {
		return out, err
	}
	if !caps.ImageGeneration {
		return out, errUnsupported
	}
	params := map[string]any{
		"cwd": dir, "ephemeral": true, "sandbox": "read-only", "approvalPolicy": "never", "environments": []any{},
		"baseInstructions": imageBaseInstructions, "developerInstructions": imageDeveloperInstructions, "dynamicTools": []any{},
	}
	if err := disableHostMCP(p, dir, params); err != nil {
		return out, err
	}
	var thread struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		InstructionSources []string `json:"instructionSources"`
	}
	if err := p.request(4, "thread/start", params, &thread); err != nil {
		return out, err
	}
	if !validThreadID(thread.Thread.ID) {
		return out, ErrProtocol
	}
	out.threadID = thread.Thread.ID
	for _, path := range thread.InstructionSources {
		allowed := false
		for _, expected := range instructions {
			if filepath.Clean(path) == expected {
				allowed = true
				break
			}
		}
		if !allowed {
			return out, ErrIsolation
		}
	}
	var turn struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := p.request(5, "turn/start", map[string]any{"threadId": out.threadID, "input": imageTurnInput(text, references)}, &turn); err != nil {
		return out, err
	}
	if turn.Turn.ID == "" {
		return out, ErrProtocol
	}
	for {
		msg, err := p.read()
		if err != nil {
			return out, err
		}
		if len(msg.ID) > 0 {
			// The image turn registers no dynamic tools and approves nothing.
			// 生图回合不注册动态工具，也不批准任何请求。
			return out, ErrUnexpectedTool
		}
		var n struct {
			ThreadID  string          `json:"threadId"`
			Error     json.RawMessage `json:"error"`
			WillRetry bool            `json:"willRetry"`
			TurnID    string          `json:"turnId"`
			Item      struct {
				Type          string               `json:"type"`
				Status        string               `json:"status"`
				Result        string               `json:"result"`
				RevisedPrompt *string              `json:"revisedPrompt"`
				Failure       json.RawMessage      `json:"failure"`
				InputImages   []reportedInputImage `json:"inputImages"`
			} `json:"item"`
			Turn struct {
				ID     string          `json:"id"`
				Error  json.RawMessage `json:"error"`
				Status string          `json:"status"`
			} `json:"turn"`
		}
		if json.Unmarshal(msg.Params, &n) != nil {
			return out, ErrProtocol
		}
		if (n.ThreadID != "" && n.ThreadID != out.threadID) || (n.TurnID != "" && n.TurnID != turn.Turn.ID) {
			return out, ErrProtocol
		}
		switch msg.Method {
		case "item/completed":
			if n.Item.Type != "imageGeneration" {
				continue
			}
			if failure := imageFailure(n.Item.Failure); failure != nil {
				return out, failure
			}
			if err := checkInputImages(n.Item.InputImages, references); err != nil {
				return out, err
			}
			data, contentType, err := decodeImage(n.Item.Result)
			if err != nil {
				return out, err
			}
			out.data, out.contentType = data, contentType
			if n.Item.RevisedPrompt != nil && len(*n.Item.RevisedPrompt) <= runtime.MaxImagePromptBytes && utf8.ValidString(*n.Item.RevisedPrompt) {
				out.revisedPrompt = *n.Item.RevisedPrompt
			}
			// Stop at the first image so one request can never yield two.
			// 在第一张图处停止，一次请求永远不会产出两张。
			return out, nil
		case "turn/completed":
			if n.Turn.ID != turn.Turn.ID {
				return out, ErrProtocol
			}
			if n.Turn.Status == "failed" {
				return out, turnFailure(p, n.Turn.Error)
			}
			return out, errNoImage
		case "error":
			if n.WillRetry {
				p.retries++
				continue
			}
			return out, turnFailure(p, n.Error)
		}
	}
}

// imageFailure maps a reported image failure to a fixed error category.
// imageFailure 把上报的生图失败映射为固定错误类别。
func imageFailure(raw json.RawMessage) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var failure struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &failure) == nil {
		switch failure.Type {
		case "usageLimitExceeded", "rateLimitExceeded":
			return errRateLimited
		case "serverOverloaded":
			return errTurnOverloaded
		case "unauthorized":
			return ErrAuthentication
		case "badRequest":
			return errTurnRejected
		}
	}
	return ErrTurn
}

// decodeImage decodes a bounded base64 image and detects its type from the bytes.
// decodeImage 解码有界的 base64 图像，并依据字节判定其类型。
func decodeImage(encoded string) ([]byte, string, error) {
	if encoded == "" {
		return nil, "", errNoImage
	}
	if base64.StdEncoding.DecodedLen(len(encoded)) > runtime.MaxImageBytes+2 {
		return nil, "", ErrProtocol
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 || len(data) > runtime.MaxImageBytes {
		return nil, "", ErrProtocol
	}
	contentType := http.DetectContentType(data)
	if !imageContentTypes[contentType] {
		return nil, "", ErrProtocol
	}
	return data, contentType, nil
}

// validThreadID accepts only identifiers that are safe as one path element.
// validThreadID 只接受可安全作为单个路径元素的标识符。
func validThreadID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// removeSavedImages deletes the copy Codex saves under CODEX_HOME for this
// thread. The directory is derived from the validated thread ID, never from
// a path the app-server reported, so this cannot delete anything else.
//
// removeSavedImages 删除 Codex 为本线程保存在 CODEX_HOME 下的副本。目录由校验
// 过的线程 ID 推导，从不取自 app-server 报告的路径，因此不可能删到别的东西。
func removeSavedImages(env []string, threadID string) {
	home := codexHomeDir(env)
	if home == "" || !filepath.IsAbs(home) || !validThreadID(threadID) {
		return
	}
	_ = os.RemoveAll(filepath.Join(home, "generated_images", threadID))
}

// imageStream hands out one meta event and then bounded slices of the image.
// imageStream 先交出一个元数据事件，再交出图像的有界切片。
type imageStream struct {
	mu        sync.Mutex
	meta      *runtime.ImageMeta
	data      []byte
	sentMeta  bool
	offset    int
	committed bool
	closed    bool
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
		return runtime.ImageEvent{Meta: s.meta}, nil
	}
	if s.offset >= len(s.data) {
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
	s.closed, s.data = true, nil
	return nil
}

var _ runtime.ImageRuntime = (*Runtime)(nil)
