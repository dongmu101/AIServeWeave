// Package apimart implements APIMart's official Nano Banana 3 asynchronous image API.
package apimart

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"AIServeWeave/common/runtime"
)

type adapter struct {
	cfg           runtime.Config
	deps          runtime.Dependencies
	api, download *http.Client
	root          context.Context
	close         context.CancelFunc
	slots         *runtime.Limiter
	poll          time.Duration
}

var _ runtime.ImageRuntime = (*adapter)(nil)

func fail(code runtime.ErrorCode) error {
	return &runtime.RuntimeError{Kind: runtime.KindAPIMart, Code: code, Message: "APIMart: " + string(code)}
}
func New(c runtime.Config, d runtime.Dependencies) (runtime.Runtime, error) {
	c = c.Normalize()
	if c.Kind != runtime.KindAPIMart || c.BaseURL != runtime.DefaultBaseURL(c.Kind) || strings.TrimSpace(c.APIKey) == "" || len(c.Models) > 1 || len(c.Models) == 1 && c.Models[0] != runtime.APIMartModel {
		return nil, fail(runtime.ErrorInvalidConfig)
	}
	api := *d.HTTPClient
	api.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	root, cancel := context.WithCancel(context.Background())
	return &adapter{cfg: c, deps: d, api: &api, download: downloadClient(), root: root, close: cancel, slots: runtime.NewLimiter(c.MaxConcurrent), poll: 4 * time.Second}, nil
}
func (a *adapter) Descriptor() runtime.Descriptor {
	return runtime.Descriptor{ID: a.cfg.ID, Kind: a.cfg.Kind, MaxConcurrent: a.cfg.MaxConcurrent}
}
func (a *adapter) Close() error {
	a.slots.Close()
	a.close()
	a.download.CloseIdleConnections()
	return nil
}

// Discovery is declarative. Never submit a billable probe.
func (a *adapter) Probe(context.Context) (runtime.ProbeResult, error) {
	return runtime.ProbeResult{Kind: a.cfg.Kind, IdentityVerified: false, Evidence: "APIMart configured; key not verified", ProbedAt: a.deps.Clock.Now()}, nil
}
func (a *adapter) Health(context.Context) (runtime.HealthReport, error) {
	return runtime.HealthReport{State: runtime.StateHealthy, CheckedAt: a.deps.Clock.Now()}, nil
}
func (a *adapter) Discover(context.Context) (runtime.Discovery, error) {
	caps := runtime.CapabilitySet{}
	for _, c := range []runtime.Capability{runtime.CapabilityImageGeneration, runtime.CapabilityImageEdit, runtime.CapabilityImageStudio} {
		caps[c] = runtime.CapabilityEvidence{Capability: c, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile}
	}
	return runtime.Discovery{Models: []runtime.Model{{ID: runtime.APIMartModel, Capabilities: caps}}, Capabilities: caps, DiscoveredAt: a.deps.Clock.Now()}, nil
}

func basic(size string) runtime.StudioImageOptions {
	o := runtime.StudioImageOptions{Mode: "generate"}
	w, h, ok := runtime.ParseImageSize(size)
	if !ok {
		return o
	}
	o.Resolution = "1K"
	if max(w, h) > 1024 {
		o.Resolution = "2K"
	}
	if max(w, h) > 2048 {
		o.Resolution = "4K"
	}
	diff := math.Inf(1)
	for _, s := range runtime.StudioRatios[1:] {
		var x, y float64
		fmt.Sscanf(s, "%f:%f", &x, &y)
		if v := math.Abs(math.Log(x / y * float64(h) / float64(w))); v < diff {
			diff = v
			o.Ratio = s
		}
	}
	return o
}

func maskValid(base, mask []byte) bool {
	b, _, err := image.DecodeConfig(bytes.NewReader(base))
	if err != nil {
		return false
	}
	m, err := png.DecodeConfig(bytes.NewReader(mask))
	if err != nil || b.Width != m.Width || b.Height != m.Height || max(b.Width, b.Height) > 8192 || max(b.Width, b.Height) > 8*min(b.Width, b.Height) || b.Width*b.Height < 250000 || b.Width*b.Height > 4194304 {
		return false
	}
	src, _, err := image.Decode(bytes.NewReader(base))
	if err != nil {
		return false
	}
	if im, ok := src.(interface{ Opaque() bool }); !ok || !im.Opaque() {
		return false
	}
	_, err = png.Decode(bytes.NewReader(mask))
	return err == nil
}
func payload(r runtime.ImageRequest) (map[string]any, error) {
	o := basic(r.Size)
	if r.Studio != nil {
		o = *r.Studio
	}
	invalid := fail(runtime.ErrorProtocol)
	if r.Model != runtime.APIMartModel || !o.Valid(r.Prompt, len(r.Images), len(r.Mask) > 0) || len(r.Mask) > runtime.StudioFileLimit {
		return nil, invalid
	}
	p := map[string]any{"model": r.Model}
	for k, v := range map[string]string{"size": o.Ratio, "resolution": o.Resolution, "background": o.Background, "output_format": o.Format, "prompt": strings.TrimSpace(r.Prompt)} {
		if v != "" {
			p[k] = v
		}
	}
	if o.Count > 1 {
		p["n"] = o.Count
	}
	var refs []string
	total := 0
	for _, im := range r.Images {
		total += len(im.Data)
		if len(im.Data) > runtime.StudioFileLimit || total > runtime.StudioReferenceLimit || runtime.ImageInputType(im.Data) != im.ContentType || im.ContentType == "" || o.Mode == "svg" && im.ContentType == "image/gif" {
			return nil, invalid
		}
		if o.Mode == "upscale" && o.Resolution == "8K" {
			if cfg, _, err := image.DecodeConfig(bytes.NewReader(im.Data)); err == nil && int64(cfg.Width)*int64(cfg.Height) <= 2097152 {
				return nil, invalid
			}
		}
		refs = append(refs, "data:"+im.ContentType+";base64,"+base64.StdEncoding.EncodeToString(im.Data))
	}
	if len(refs) > 0 {
		p["image_urls"] = refs
	}
	switch o.Mode {
	case "mask":
		if !maskValid(r.Images[0].Data, r.Mask) {
			return nil, invalid
		}
		p["mask_url"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(r.Mask)
	case "layers":
		p["layer_decomposition"] = true
		p["output_format"] = "png"
	case "svg", "upscale":
		p["task"] = o.Mode
	}
	return p, nil
}

func (a *adapter) request(ctx context.Context, path string, body io.Reader, result any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, a.cfg.BaseURL+path, body)
	if err != nil {
		return fail(runtime.ErrorProtocol)
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.api.Do(req)
	if err != nil {
		return fail(runtime.ErrorConnection)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 401, 403:
		return fail(runtime.ErrorUnauthorized)
	case 402, 429:
		return fail(runtime.ErrorRateLimited)
	}
	if resp.StatusCode != 200 {
		return fail(runtime.ErrorUpstream)
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result) != nil {
		return fail(runtime.ErrorProtocol)
	}
	return nil
}

var taskID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,180}$")

type task struct {
	Status string
	Cost   json.Number
	Result struct{ Images []struct{ URL []string } }
}

func (a *adapter) run(ctx context.Context, r runtime.ImageRequest, out *runtime.ChanStream[runtime.ImageEvent]) error {
	p, err := payload(r)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return fail(runtime.ErrorProtocol)
	}
	var submit struct {
		Data []struct {
			ID string `json:"task_id"`
		}
	}
	if err = a.request(ctx, "/v1/images/generations", bytes.NewReader(encoded), &submit); err != nil {
		return err
	}
	if len(submit.Data) != 1 || !taskID.MatchString(submit.Data[0].ID) {
		return fail(runtime.ErrorProtocol)
	}
	id := submit.Data[0].ID
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(a.poll):
		}
		var t struct{ Data task }
		if err = a.request(ctx, "/v1/tasks/"+id, nil, &t); err != nil {
			var re *runtime.RuntimeError
			if errors.As(err, &re) && (re.Code == runtime.ErrorConnection || re.Code == runtime.ErrorRateLimited) {
				continue
			}
			return err
		}
		switch t.Data.Status {
		case "pending", "processing", "submitted", "queued":
			continue
		case "completed":
		default:
			return fail(runtime.ErrorUpstream)
		}
		var urls []string
		for _, im := range t.Data.Result.Images {
			urls = append(urls, im.URL...)
		}
		if a.deps.Logger != nil {
			a.deps.Logger.Info("APIMart image task completed", "task_id", id, "outputs", len(urls), "cost_usd", t.Data.Cost.String())
		}
		if len(urls) == 0 || len(urls) > 14 {
			return fail(runtime.ErrorProtocol)
		}
		if r.Studio == nil {
			urls = urls[:1]
		} else {
			switch r.Studio.Mode {
			case "svg":
				if len(urls) != 2 {
					return fail(runtime.ErrorProtocol)
				}
			case "upscale":
				if len(urls) != len(r.Images) {
					return fail(runtime.ErrorProtocol)
				}
			case "layers":
				if len(urls) > 7 {
					return fail(runtime.ErrorProtocol)
				}
			}
		}
		for i, u := range urls {
			svg := r.Studio != nil && r.Studio.Mode == "svg" && i == 0
			if err := a.send(ctx, u, svg, r.Studio != nil, out); err != nil {
				return err
			}
		}
		return nil
	}
}

type stream struct {
	*runtime.ChanStream[runtime.ImageEvent]
	cancel context.CancelFunc
}

func (s *stream) Close() error { s.cancel(); return s.ChanStream.Close() }
func (a *adapter) GenerateImage(ctx context.Context, r runtime.ImageRequest) (runtime.Stream[runtime.ImageEvent], error) {
	release, err := a.slots.Acquire()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, a.cfg.RequestTimeout)
	stop := context.AfterFunc(a.root, cancel)
	out := runtime.NewChanStream[runtime.ImageEvent](1)
	go func() {
		defer release()
		defer cancel()
		defer stop()
		err := a.run(ctx, r, out)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fail(runtime.ErrorTimeout)
		}
		out.CloseWithError(err)
	}()
	return &stream{out, cancel}, nil
}
