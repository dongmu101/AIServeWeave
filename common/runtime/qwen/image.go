package qwen

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"AIServeWeave/common/mediafetch"
	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
)

// imageLimits is what an image family accepts.
// imageLimits 是一个图像模型族接受的内容。
type imageLimits struct {
	maxImages     int
	maxImageBytes int
	// minSide and maxSide are the sides of the smallest and largest square
	// whose pixel count an output may have; textMaxSide is the largest one
	// without reference images.
	// minSide 与 maxSide 是输出像素总数所允许的最小与最大正方形的边长；textMaxSide 是
	// 没有参考图时的最大值。
	minSide, maxSide, textMaxSide float64
}

func imageLimitsFor(model string) imageLimits {
	switch model = strings.ToLower(model); {
	case hasFamily(model, []string{"wan2.7-image-pro"}):
		return imageLimits{maxImages: 9, maxImageBytes: 20 << 20, minSide: 768, maxSide: 2048, textMaxSide: 4096}
	case hasFamily(model, []string{"wan2.7-image"}):
		return imageLimits{maxImages: 9, maxImageBytes: 20 << 20, minSide: 768, maxSide: 2048, textMaxSide: 2048}
	}
	return imageLimits{maxImages: 3, maxImageBytes: 10 << 20, minSide: 512, maxSide: 2048, textMaxSide: 2048}
}

// fitSize maps a requested size onto the provider's "width*height": the
// requested aspect ratio (at most 8:1) at the nearest permitted pixel count,
// on a 16-pixel grid. An empty size leaves the choice to the model.
//
// fitSize 把请求的尺寸映射为供应商的 "宽*高"：保持请求的宽高比（至多 8:1），取最接近的
// 允许像素数，对齐到 16 像素网格。空尺寸交给模型决定。
func fitSize(size string, l imageLimits, references bool) string {
	w, h, ok := runtime.ParseImageSize(size)
	if size == "" || !ok {
		return ""
	}
	top := l.textMaxSide
	if references {
		top = l.maxSide
	}
	ratio := min(8, max(1.0/8, float64(w)/float64(h)))
	side := min(top, max(l.minSide, math.Sqrt(float64(w)*float64(h))))
	const grid = 16
	x := math.Round(side*math.Sqrt(ratio)/grid) * grid
	y := math.Round(side/math.Sqrt(ratio)/grid) * grid
	for x*y > top*top || x > 8*y || y > 8*x {
		if x >= y {
			x -= grid
		} else {
			y -= grid
		}
	}
	for x*y < l.minSide*l.minSide {
		if x <= y {
			x += grid
		} else {
			y += grid
		}
	}
	return fmt.Sprintf("%d*%d", int(x), int(y))
}

type imageContent struct {
	Image string `json:"image,omitempty"`
	Text  string `json:"text,omitempty"`
}

type imageMessage struct {
	Role    string         `json:"role"`
	Content []imageContent `json:"content"`
}

type imageRequest struct {
	Model string `json:"model"`
	Input struct {
		Messages []imageMessage `json:"messages"`
	} `json:"input"`
	Parameters struct {
		Size      string `json:"size,omitempty"`
		Count     int    `json:"n"`
		Watermark bool   `json:"watermark"`
	} `json:"parameters"`
}

// imageBody builds the request, or says why req cannot be served. Exactly one
// image is asked for: images are billed one by one.
//
// imageBody 构造请求，或说明 req 为何无法提供服务。恰好请求一张图像：图像按张计费。
func imageBody(req runtime.ImageRequest) (imageRequest, error) {
	var body imageRequest
	l := imageLimitsFor(req.Model)
	switch {
	case req.Studio != nil || len(req.Mask) > 0:
		return body, errors.New("advanced image options are not supported by this model")
	case strings.TrimSpace(req.Prompt) == "" || len(req.Prompt) > runtime.MaxImagePromptBytes || !utf8.ValidString(req.Prompt):
		return body, errors.New("the prompt is empty, too long or not UTF-8")
	case !runtime.ValidImageSize(req.Size) || !runtime.ValidImageInputs(req.Images):
		return body, errors.New("the size or a reference image is invalid")
	case len(req.Images) > l.maxImages:
		return body, fmt.Errorf("at most %d reference images are accepted", l.maxImages)
	}
	message := imageMessage{Role: "user"}
	for _, image := range req.Images {
		if len(image.Data) > l.maxImageBytes || image.ContentType == "image/gif" {
			return body, fmt.Errorf("reference images must be PNG, JPEG or WebP of at most %d MiB", l.maxImageBytes>>20)
		}
		message.Content = append(message.Content, imageContent{Image: "data:" + image.ContentType + ";base64," + base64.StdEncoding.EncodeToString(image.Data)})
	}
	message.Content = append(message.Content, imageContent{Text: req.Prompt})
	body.Model = req.Model
	body.Input.Messages = []imageMessage{message}
	body.Parameters.Size = fitSize(req.Size, l, len(req.Images) > 0)
	body.Parameters.Count = 1
	return body, nil
}

// GenerateImage asks for one image, downloads it from the temporary link the
// provider answers with and returns it in slices. The provider bills the
// image as soon as it exists, so a failed download is tried again but the
// generation never is.
//
// GenerateImage 请求一张图像，从供应商答复的临时链接下载后分块返回。图像一经生成供应商
// 即计费，因此下载失败会重试，生成则绝不重试。
func (r *Runtime) GenerateImage(ctx context.Context, req runtime.ImageRequest) (runtime.Stream[runtime.ImageEvent], error) {
	const op = "image_generate"
	need := []runtime.Capability{runtime.CapabilityImageGeneration}
	if len(req.Images) > 0 {
		need = append(need, runtime.CapabilityImageEdit)
	}
	release, err := r.base.BeginRequest(op, req.Model, need...)
	if err != nil {
		return nil, err
	}
	defer release()
	body, err := imageBody(req)
	if err != nil {
		return nil, r.base.Errorf(runtime.ErrorInvalidConfig, op, "%v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()

	var resp struct {
		Output struct {
			Choices []struct {
				Message struct {
					Content []imageContent `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		} `json:"output"`
		Usage struct {
			ImageCount int64 `json:"image_count"`
		} `json:"usage"`
	}
	if err := r.native(ctx, op, http.MethodPost, imagePath, false, body, &resp); err != nil {
		return nil, mediaFailure(err)
	}
	var link string
	for _, choice := range resp.Output.Choices {
		for _, content := range choice.Message.Content {
			if link == "" {
				link = content.Image
			}
		}
	}
	if link == "" {
		return nil, r.base.Errorf(runtime.ErrorProtocol, op, "the provider returned no image")
	}
	data, err := r.fetchImage(ctx, link)
	if err != nil {
		return nil, r.downloadFailure(ctx, op, err)
	}
	meta := runtime.ImageMeta{ContentType: runtime.ImageInputType(data), Size: int64(len(data)), Usage: &runtime.Usage{}}
	if meta.ContentType == "" {
		return nil, r.base.Errorf(runtime.ErrorProtocol, op, "the provider returned a file that is not an image")
	}
	meta.Usage.AddDetail(pricing.MeterImage, max(1, resp.Usage.ImageCount))

	chunks := (len(data) + runtime.MaxImageChunkBytes - 1) / runtime.MaxImageChunkBytes
	out := runtime.NewChanStream[runtime.ImageEvent](1 + chunks)
	out.Send(runtime.ImageEvent{Meta: &meta})
	for len(data) > 0 {
		n := min(len(data), runtime.MaxImageChunkBytes)
		out.Send(runtime.ImageEvent{Data: data[:n:n]})
		data = data[n:]
	}
	out.CloseWithError(nil)
	return out, nil
}

// downloadAttempts is how often a finished image's link is tried.
// downloadAttempts 是对已生成图像的链接尝试下载的次数。
const downloadAttempts = 3

func (r *Runtime) fetchImage(ctx context.Context, link string) ([]byte, error) {
	var lastErr error
	for attempt := range downloadAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
			}
		}
		body, _, _, err := mediafetch.Open(ctx, r.download, link, runtime.MaxImageBytes)
		if err == nil {
			var data []byte
			data, err = io.ReadAll(body)
			_ = body.Close()
			if err == nil {
				return data, nil
			}
		}
		if lastErr = err; ctx.Err() != nil || errors.Is(err, mediafetch.ErrTooLarge) || errors.Is(err, mediafetch.ErrURL) || errors.Is(err, mediafetch.ErrExpired) {
			break
		}
	}
	return nil, lastErr
}

// downloadFailure classifies a failed result download. The result was billed
// already, so it is never marked retryable.
//
// downloadFailure 为失败的结果下载分类。结果已经计费，因此从不标记为可重试。
func (r *Runtime) downloadFailure(ctx context.Context, operation string, err error) error {
	code := runtime.ErrorUpstream
	switch {
	case ctx.Err() != nil:
		code = runtime.ErrorTimeout
	case errors.Is(err, mediafetch.ErrTooLarge):
		code = runtime.ErrorResponseTooLarge
	case errors.Is(err, mediafetch.ErrURL):
		code = runtime.ErrorProtocol
	}
	return r.base.Errorf(code, operation, "the generated file could not be downloaded from the provider")
}
