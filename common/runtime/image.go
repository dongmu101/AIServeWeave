package runtime

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Image generation bounds shared by every hop. They are contract values, not
// tuning knobs: the Agent refuses to produce more and the Gateway refuses to
// accept more, so both sides must agree on the same numbers.
//
// 图像生成在每一跳共用的上限。它们是契约值而非调优旋钮：Agent 拒绝产出更多，
// Gateway 拒绝接收更多，因此两边必须认同同一组数字。
const (
	// MaxImagePromptBytes bounds ImageRequest.Prompt.
	// MaxImagePromptBytes 限制 ImageRequest.Prompt 的字节数。
	MaxImagePromptBytes = 32 << 10
	// MaxImageBytes bounds one generated image, matching the Gateway's
	// synchronous b64_json response limit.
	// MaxImageBytes 限制单张生成图像的字节数，与 Gateway 同步 b64_json 响应上限一致。
	MaxImageBytes = 32 << 20
	// MaxImageChunkBytes bounds the Data of one ImageEvent, keeping each
	// tunnel frame far below the frame limit.
	// MaxImageChunkBytes 限制单个 ImageEvent 的 Data，使每个隧道帧远低于帧上限。
	MaxImageChunkBytes = 256 << 10
	// MaxImageInputs bounds ImageRequest.Images, matching OpenAI's image
	// edit limit of 16 input images.
	// MaxImageInputs 限制 ImageRequest.Images 的张数，与 OpenAI 图像编辑的 16 张上限一致。
	MaxImageInputs = 16
	// MaxImageInputBytes bounds all of ImageRequest.Images together. The
	// request crosses the tunnel as one message, so this keeps it well under
	// the tunnel's message limit.
	// MaxImageInputBytes 限制 ImageRequest.Images 的总字节数。请求作为一条消息穿过隧道，
	// 因此这个值使它远低于隧道的消息上限。
	MaxImageInputBytes = 24 << 20
	// MaxImageSide bounds each side of ImageRequest.Size.
	// MaxImageSide 限制 ImageRequest.Size 的每一边。
	MaxImageSide = 16384
)

// imageInputTypes is the closed set of reference image formats, detected
// from the bytes.
// imageInputTypes 是参考图格式的封闭集合，依据字节判定。
var imageInputTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}

// ImageRequest asks for exactly one generated image. It carries a model ID,
// a prompt, an optional size hint and optional reference images as bytes:
// no URL, path, header or credential.
//
// ImageRequest 请求生成恰好一张图像。它携带模型 ID、提示词、可选的尺寸提示与可选的
// 参考图字节，不含 URL、路径、请求头或凭据。
type ImageRequest struct {
	// Model is an image model ID the runtime itself published.
	// Model 是运行时自己发布的图像模型 ID。
	Model string
	// Prompt describes the image; it must never be logged.
	// Prompt 描述要生成的图像，绝不能写入日志。
	Prompt string
	// TenantID and KeyID identify the authenticated caller; they are not credentials.
	// TenantID 与 KeyID 标识已认证的调用方，它们不是凭据。
	TenantID string
	KeyID    string
	// Size is "<width>x<height>" or empty. It is a hint, not a contract: a
	// backend that cannot choose its output size passes it to the model in
	// words (ImageSizeHint), so the image may come out at another size.
	// Size 为「<宽>x<高>」或空。它是提示而不是契约：无法选择输出尺寸的后端以文字形式
	// 交给模型（见 ImageSizeHint），因此图像可能是别的尺寸。
	Size string
	// Images are reference images, in order. Only a model published with
	// CapabilityImageEdit takes them; see ValidImageInputs for the bounds.
	// Images 是按顺序排列的参考图。只有带 CapabilityImageEdit 发布的模型接受它们；
	// 上限见 ValidImageInputs。
	Images []ImageInput
	Studio *StudioImageOptions
	Mask   []byte
}

// ImageInput is one reference image. ContentType is detected from Data.
// ImageInput 是一张参考图。ContentType 依据 Data 判定。
type ImageInput struct {
	ContentType string
	Data        []byte
}

// ValidImageSize reports whether size is empty or "<width>x<height>" with
// both sides decimal integers between 1 and MaxImageSide, without sign or
// leading zero.
//
// ValidImageSize 报告 size 是否为空，或为「<宽>x<高>」且两边都是 1 到 MaxImageSide
// 之间、不带符号与前导零的十进制整数。
func ValidImageSize(size string) bool {
	if size == "" {
		return true
	}
	_, _, ok := ParseImageSize(size)
	return ok
}

// ParseImageSize reads a non-empty "<width>x<height>" size.
// ParseImageSize 读取非空的「<宽>x<高>」尺寸。
func ParseImageSize(size string) (width, height int, ok bool) {
	w, h, found := strings.Cut(size, "x")
	if !found {
		return 0, 0, false
	}
	side := func(s string) int {
		if s == "" || s[0] == '0' || len(s) > 5 {
			return 0
		}
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return 0
			}
		}
		n, _ := strconv.Atoi(s)
		if n > MaxImageSide {
			return 0
		}
		return n
	}
	width, height = side(w), side(h)
	return width, height, width > 0 && height > 0
}

// ImageInputType returns the content type of a reference image detected
// from its bytes, or "" when it is not one of the accepted formats (PNG,
// JPEG, WebP, GIF).
//
// ImageInputType 返回依据字节判定的参考图内容类型；不是可接受的格式（PNG、JPEG、
// WebP、GIF）时返回 ""。
func ImageInputType(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	if t := http.DetectContentType(data); imageInputTypes[t] {
		return t
	}
	return ""
}

// ValidImageInputs reports whether images are within the reference image
// contract: at most MaxImageInputs, each non-empty with a ContentType that
// matches its bytes, at most MaxImageInputBytes together.
//
// ValidImageInputs 报告 images 是否符合参考图契约：至多 MaxImageInputs 张，每张非空且
// ContentType 与字节相符，合计至多 MaxImageInputBytes。
func ValidImageInputs(images []ImageInput) bool {
	if len(images) > MaxImageInputs {
		return false
	}
	total := 0
	for _, image := range images {
		if total += len(image.Data); total > MaxImageInputBytes {
			return false
		}
		if image.ContentType == "" || ImageInputType(image.Data) != image.ContentType {
			return false
		}
	}
	return true
}

// ImageSizeHint is the sentence a backend that cannot choose its output size
// adds to the prompt for a size, or "" for no size. It names the aspect
// ratio first, since that is what an image model can most often honour.
//
// ImageSizeHint 是无法选择输出尺寸的后端为某个尺寸追加到提示词中的句子；没有尺寸时为
// ""。它先给出宽高比，因为这是图像模型最常能做到的。
func ImageSizeHint(size string) string {
	w, h, ok := ParseImageSize(size)
	if size == "" || !ok {
		return ""
	}
	a, b := w, h
	for b != 0 {
		a, b = b, a%b
	}
	orientation := "square"
	switch {
	case w > h:
		orientation = "landscape"
	case w < h:
		orientation = "portrait"
	}
	return fmt.Sprintf("Output size: a %s image with aspect ratio %d:%d, %dx%d pixels or as close to that as possible.", orientation, w/a, h/a, w, h)
}

// ImageMeta describes the image whose bytes follow it.
// ImageMeta 描述随后到达字节的那张图像。
type ImageMeta struct {
	// ContentType is detected from the bytes, never from a file name.
	// ContentType 依据字节内容判定，从不依据文件名。
	ContentType string
	// Size is the exact total of every following ImageEvent.Data.
	// Size 是随后所有 ImageEvent.Data 的精确总字节数。
	Size int64
	// RevisedPrompt is the prompt the backend actually used, when it reports one.
	// RevisedPrompt 是后端实际使用的提示词，后端报告时才有值。
	RevisedPrompt string
	Usage         *Usage
}

// ImageEvent is one element of an image generation stream. The first event
// carries Meta and no Data; every later event carries Data only, in order.
//
// ImageEvent 是图像生成流中的一个元素。第一个事件只携带 Meta、不含 Data；
// 之后每个事件只按顺序携带 Data。
type ImageEvent struct {
	Meta *ImageMeta
	Data []byte
}

// ImageRuntime is the optional interface of a runtime that can generate
// images. It is optional, like MessagesRuntime, so backends without the
// feature need no stub method.
//
// ImageRuntime 是可生成图像的运行时所实现的可选接口。与 MessagesRuntime 一样
// 是可选的，不具备该能力的后端无需实现空方法。
type ImageRuntime interface {
	Runtime
	// GenerateImage streams one image as a Meta event followed by bounded Data
	// events. Each event is bounded by MaxImageChunkBytes. A backend that
	// receives a completed image may retain up to MaxImageBytes before
	// slicing it into events; tunnel forwarding holds only one event at a time.
	//
	// GenerateImage 以一个 Meta 事件加若干有界 Data 事件流式返回一张图像。
	// 每个事件受 MaxImageChunkBytes 限制。后端接收完整成品图像时，可在拆分事件前
	// 保留最多 MaxImageBytes；隧道转发每次只持有一个事件。
	GenerateImage(ctx context.Context, req ImageRequest) (Stream[ImageEvent], error)
}
