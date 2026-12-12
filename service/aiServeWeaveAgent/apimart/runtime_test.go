package apimart

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(s string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(s)), ContentLength: int64(len(s))}
}
func TestMaskedTask(t *testing.T) {
	var img bytes.Buffer
	png.Encode(&img, image.NewGray(image.Rect(0, 0, 500, 500)))
	posts, gets := 0, 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing auth")
		}
		if r.Method == "POST" {
			posts++
			var p map[string]any
			if json.NewDecoder(r.Body).Decode(&p) != nil || p["model"] != runtime.APIMartModel || p["mask_url"] == nil || p["image_urls"] == nil || p["size"] != nil || p["task"] != nil || p["resolution"] != nil || p["background"] != nil {
				t.Error("incorrect mask payload")
			}
			return response(`{"data":[{"task_id":"task_123"}]}`), nil
		}
		gets++
		if r.URL.Path != "/v1/tasks/task_123" {
			t.Error("wrong polling path")
		}
		if gets == 1 {
			return response(`{"data":{"status":"processing"}}`), nil
		}
		return response(`{"data":{"status":"completed","result":{"images":[{"url":["https://cdn.example/image"]}]}}}`), nil
	})}
	rt, err := New(runtime.Config{Kind: runtime.KindAPIMart, ID: "test", APIKey: "secret"}, runtime.Dependencies{Clock: runtime.NewSystemClock(), HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	a := rt.(*adapter)
	defer a.Close()
	a.poll = time.Millisecond
	a.download.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" {
			t.Error("API key leaked")
		}
		return response(img.String()), nil
	})
	in := runtime.ImageRequest{Model: runtime.APIMartModel, Prompt: "swap", Studio: &runtime.StudioImageOptions{Mode: "mask"}, Mask: img.Bytes(), Images: []runtime.ImageInput{{Data: img.Bytes(), ContentType: "image/png"}}}
	stream, err := a.GenerateImage(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	first, err := stream.Recv()
	if err != nil || first.Meta == nil || first.Meta.Size != int64(img.Len()) {
		t.Fatalf("meta %v %v", first.Meta, err)
	}
	second, err := stream.Recv()
	if err != nil || !bytes.Equal(second.Data, img.Bytes()) {
		t.Fatal("bad image")
	}
	if _, err := stream.Recv(); err != io.EOF || posts != 1 || gets != 2 {
		t.Fatalf("terminal %v, posts %d polls %d", err, posts, gets)
	}
	in.Mask = img.Bytes()[:10]
	if _, err := payload(in); err == nil {
		t.Fatal("truncated mask accepted")
	}
}
func TestModes(t *testing.T) {
	for _, mode := range []string{"generate", "svg", "upscale", "layers"} {
		r := runtime.ImageRequest{Model: runtime.APIMartModel, Prompt: "edit", Studio: &runtime.StudioImageOptions{Mode: mode, Resolution: "2K"}, Images: []runtime.ImageInput{{ContentType: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")}}}
		if mode == "upscale" {
			r.Prompt = ""
		}
		p, err := payload(r)
		if err != nil {
			t.Fatal(mode, err)
		}
		if (mode == "svg" || mode == "upscale") && p["task"] != mode || mode == "layers" && p["layer_decomposition"] != true {
			t.Fatal(mode)
		}
	}
	if o := basic("2048x1152"); o.Ratio != "16:9" || o.Resolution != "2K" {
		t.Fatal(o)
	}
}
