package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"

	"AIServeWeave/common/runtime"
)

const imageOperation = "image_generate"

// GenerateImage uses the same versioned URL, local credentials and redirect
// policy as chat. Never forward an upstream error body (it may echo inputs).
func GenerateImage(ctx context.Context, c *Client, in runtime.ImageRequest) (runtime.ImageMeta, []byte, error) {
	var meta runtime.ImageMeta
	req, err := imageRequest(ctx, c, in)
	if err != nil {
		return meta, nil, c.localError(imageOperation, runtime.ErrorInvalidConfig, "invalid image or mask")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return meta, nil, c.imageTransportError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e := c.localError(imageOperation, runtime.ErrorCodeFromStatus(resp.StatusCode), "image request rejected by upstream")
		e.StatusCode = resp.StatusCode
		if e.Code == runtime.ErrorRateLimited {
			e.RetryAfter = runtime.ParseRetryAfter(resp.Header.Get("Retry-After"))
		}
		return meta, nil, e
	}
	// Base64 can exceed the chat JSON cap. Bound the envelope separately.
	limit := int64(base64.StdEncoding.EncodedLen(runtime.MaxImageBytes)) + (64 << 10)
	raw, truncated, err := readLimited(resp.Body, limit)
	if err != nil {
		return meta, nil, c.imageTransportError(ctx, err)
	}
	if truncated {
		return meta, nil, c.tooLargeError(imageOperation, resp.StatusCode)
	}
	var result struct {
		Data []struct {
			Image []byte `json:"b64_json"`
		} `json:"data"`
		Usage *struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
			Total  int `json:"total_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &result) != nil || len(result.Data) != 1 {
		return meta, nil, c.localError(imageOperation, runtime.ErrorProtocol, "expected a single base64 image")
	}
	data := result.Data[0].Image
	if len(data) > runtime.MaxImageBytes {
		return meta, nil, c.tooLargeError(imageOperation, resp.StatusCode)
	}
	meta.ContentType = runtime.ImageInputType(data)
	if meta.ContentType != "image/png" && meta.ContentType != "image/jpeg" {
		return meta, nil, c.localError(imageOperation, runtime.ErrorProtocol, "invalid generated image")
	}
	meta.Size = int64(len(data))
	if u := result.Usage; u != nil && u.Input >= 0 && u.Output >= 0 && u.Total >= 0 {
		meta.Usage = &runtime.Usage{PromptTokens: u.Input, CompletionTokens: u.Output, TotalTokens: u.Total}
	}
	return meta, data, nil
}

func (c *Client) imageTransportError(ctx context.Context, err error) error {
	e := c.transportError(ctx, imageOperation, err)
	e.Message = "image request interrupted"
	e.Cause = ctx.Err()
	e.Retryable = false
	return e
}

// The public size is a hint. Older models accept only three fixed sizes.
// Preserve supported custom dimensions on GPT Image 2 and later.
func imageSize(model string, w, h int) string {
	if w == 0 || h == 0 {
		return "auto"
	}
	if runtime.OpenAIImageCustomSize(model) {
		// Studio rounds to 8px, and its 4K long edge is 4096. Fit the
		// requested aspect into the API's 16px grid and pixel budget.
		long, short := float64(max(w, h)), float64(min(w, h))
		ratio := min(3.0, long/short)
		long = min(3840, max(long, math.Sqrt(655360*ratio)), math.Sqrt(8294400*ratio))
		x, y := int(math.Round(long/16)), int(math.Round(long/ratio/16))
		y = max(y, (x+2)/3)
		for x*y > 8294400/(16*16) {
			x--
		}
		for x*y < 655360/(16*16) {
			y++
		}
		if w < h {
			x, y = y, x
		}
		return fmt.Sprintf("%dx%d", 16*x, 16*y)
	}
	switch {
	case w > h:
		return "1536x1024"
	case h > w:
		return "1024x1536"
	default:
		return "1024x1024"
	}
}

func imageRequest(ctx context.Context, c *Client, in runtime.ImageRequest) (*http.Request, error) {
	w, h, _ := runtime.ParseImageSize(in.Size)
	fields := map[string]string{"model": in.Model, "prompt": in.Prompt}
	var mask []byte
	if o := in.Studio; o != nil {
		if o.Format != "" {
			fields["output_format"] = o.Format
		}
		if o.Background != "" {
			fields["background"] = o.Background
		}
		if o.Mode == "mask" {
			if len(in.Images) == 0 {
				return nil, errors.New("missing base image")
			}
			var err error
			mask, w, h, err = openAIMask(in.Images[0].Data, in.Mask)
			if err != nil {
				return nil, err
			}
		} else {
			switch o.Ratio {
			case "1:1":
				w, h = 1024, 1024
			case "3:2":
				w, h = 1536, 1024
			case "2:3":
				w, h = 1024, 1536
			}
			if o.Resolution == "2K" {
				switch o.Ratio {
				case "3:2":
					w, h = 2048, 1360
				case "2:3":
					w, h = 1360, 2048
				case "1:1":
					w, h = 2048, 2048
				}
			}
		}
	}
	fields["size"] = imageSize(in.Model, w, h)
	if len(in.Images) == 0 {
		body, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		return c.newRequest(ctx, http.MethodPost, "/v1/images/generations", body)
	}
	req, err := c.newRequest(ctx, http.MethodPost, "/v1/images/edits", nil)
	if err != nil {
		return nil, err
	}
	// Keep only multipart headers in memory in addition to the bounded input
	// slices. No background writer survives a canceled or rejected request.
	var envelope bytes.Buffer
	mw := multipart.NewWriter(&envelope)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	var parts []io.Reader
	add := func(name, filename, typ string, data []byte) error {
		headers := textproto.MIMEHeader{}
		headers.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, name, filename))
		headers.Set("Content-Type", typ)
		if _, err := mw.CreatePart(headers); err != nil {
			return err
		}
		parts = append(parts, bytes.NewReader(envelope.Bytes()), bytes.NewReader(data))
		req.ContentLength += int64(envelope.Len() + len(data))
		envelope = bytes.Buffer{}
		return nil
	}
	for i, im := range in.Images {
		ext := map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp"}[im.ContentType]
		if ext == "" {
			return nil, errors.New("unsupported reference format")
		}
		if err := add("image[]", fmt.Sprintf("image-%d.%s", i, ext), im.ContentType, im.Data); err != nil {
			return nil, err
		}
	}
	if len(mask) > 0 {
		if err := add("mask", "mask.png", "image/png", mask); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req.ContentLength += int64(envelope.Len())
	req.Body = io.NopCloser(io.MultiReader(append(parts, &envelope)...))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, nil
}

// Studio sends white for editable pixels, black for protected pixels. OpenAI
// edits the transparent part of an alpha mask matching the first PNG.
func openAIMask(base, mask []byte) ([]byte, int, int, error) {
	invalid := errors.New("invalid mask")
	src, err := png.DecodeConfig(bytes.NewReader(base))
	if err != nil || src.Width > runtime.MaxImageSide || src.Height > runtime.MaxImageSide || src.Width*src.Height > 4194304 {
		return nil, 0, 0, invalid
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(mask))
	if err != nil || src.Width != cfg.Width || src.Height != cfg.Height {
		return nil, 0, 0, invalid
	}
	im, err := png.Decode(bytes.NewReader(mask))
	if err != nil {
		return nil, 0, 0, invalid
	}
	alpha := image.NewNRGBA(im.Bounds())
	selected := false
	for y := 0; y < cfg.Height; y++ {
		for x := 0; x < cfg.Width; x++ {
			gray := color.GrayModel.Convert(im.At(x, y)).(color.Gray)
			a := uint8(255)
			if gray.Y >= 128 {
				a = 0
				selected = true
			}
			alpha.SetNRGBA(x, y, color.NRGBA{A: a})
		}
	}
	if !selected {
		return nil, 0, 0, invalid
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, alpha); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), cfg.Width, cfg.Height, nil
}
