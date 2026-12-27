package hosted

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	im := image.NewGray(image.Rect(0, 0, 2, 1))
	im.SetGray(1, 0, color.Gray{Y: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type imageTransport struct{ http.Handler }

func (tr imageTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	tr.ServeHTTP(w, r)
	return w.Result(), nil
}

func TestOpenAIImageRoundTrip(t *testing.T) {
	data := tinyPNG(t)
	ref := runtime.ImageInput{ContentType: "image/png", Data: data}
	for _, mode := range []string{"generate", "edit", "mask", "failure", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer private-key" {
					t.Error("authorization")
				}
				if r.URL.Path == "/v1/models" {
					io.WriteString(w, `{"data":[{"id":"gpt-4o"},{"id":"gpt-image-1.5"},{"id":"gpt-image-2"},{"id":"dall-e-3"}]}`)
					return
				}
				if r.Method != "POST" {
					t.Error(r.Method)
				}
				if mode == "edit" || mode == "mask" {
					if r.URL.Path != "/v1/images/edits" || r.ParseMultipartForm(1<<20) != nil {
						t.Error("expected multipart edit")
						return
					}
					defer r.MultipartForm.RemoveAll()
					if r.FormValue("model") != "gpt-image-1.5" || r.FormValue("prompt") != "draw" || len(r.MultipartForm.File["image[]"]) != 2 {
						t.Error("edit fields")
					}
					if mode == "mask" {
						f, _, err := r.FormFile("mask")
						if err != nil {
							t.Error(err)
							return
						}
						defer f.Close()
						im, err := png.Decode(f)
						if err != nil {
							t.Error(err)
							return
						}
						_, _, _, black := im.At(0, 0).RGBA()
						_, _, _, white := im.At(1, 0).RGBA()
						if black != 65535 || white != 0 {
							t.Error("wrong edit area")
						}
					} else if len(r.MultipartForm.File["mask"]) != 0 {
						t.Error("unexpected mask")
					}
				} else {
					var v struct{ Model, Prompt, Size string }
					if r.URL.Path != "/v1/images/generations" || json.NewDecoder(r.Body).Decode(&v) != nil || v.Model != "gpt-image-1.5" || v.Prompt != "draw" || v.Size != "1536x1024" {
						t.Error("generation request", v)
					}
				}
				if mode == "failure" {
					http.Error(w, "draw private-key", 429)
					return
				}
				if mode == "invalid" {
					io.WriteString(w, `{"data":[{"url":"https://example.invalid"}]}`)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": data}}})
			})
			rt, err := New(runtime.Config{Kind: runtime.KindOpenAI, ID: "test", APIKey: "private-key"}, runtime.Dependencies{HTTPClient: &http.Client{Transport: imageTransport{srv}}})
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			d, err := rt.Discover(t.Context())
			if err != nil || len(d.Models) != 3 {
				t.Fatalf("discovery: %v %v", d.Models, err)
			}
			for i, m := range d.Models {
				caps := runtime.Intersect(d.Capabilities, m.Capabilities)
				if (caps.Require(runtime.CapabilityChat) == nil) != (i == 0) || (caps.Require(runtime.CapabilityImageStudio) == nil) != (i != 0) {
					t.Fatal(m.ID, caps)
				}
			}
			ir := rt.(runtime.ImageRuntime)
			req := runtime.ImageRequest{Model: "gpt-image-1.5", Prompt: "draw", Size: "1920x1080"}
			if mode == "edit" || mode == "mask" {
				req.Images = []runtime.ImageInput{ref, ref}
			}
			if mode == "mask" {
				req.Size = ""
				req.Mask = data
				req.Studio = &runtime.StudioImageOptions{Mode: "mask"}
			}
			stream, err := ir.GenerateImage(context.Background(), req)
			if mode == "failure" || mode == "invalid" {
				if err == nil || strings.Contains(err.Error(), "draw") || strings.Contains(err.Error(), "private-key") {
					t.Fatal("expected sanitized error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			meta, err := stream.Recv()
			if err != nil || meta.Meta == nil || meta.Meta.Size != int64(len(data)) || meta.Meta.ContentType != "image/png" {
				t.Fatal("metadata", err)
			}
			chunk, err := stream.Recv()
			if err != nil || !bytes.Equal(data, chunk.Data) {
				t.Fatal("image data", err)
			}
			if _, err = stream.Recv(); err != io.EOF {
				t.Fatal("expected EOF", err)
			}
		})
	}
}

func TestOpenAIImageBoundaries(t *testing.T) {
	data := tinyPNG(t)
	client := &http.Client{Transport: imageTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected paid request: %s", r.URL.Path)
		}
		io.WriteString(w, `{"data":[{"id":"gpt-image-2"}]}`)
	})}}
	cfg := runtime.Config{ID: "local", Kind: runtime.KindOpenAI, Models: []string{"gpt-4o", "gpt-image-1"}}
	rt, err := New(cfg, runtime.Dependencies{HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	d, err := rt.Discover(t.Context())
	if err != nil || len(d.Models) != 2 || d.Models[1].ID != "gpt-image-1" {
		t.Fatal("declared catalogue", err)
	}
	if _, err := rt.(runtime.InferenceRuntime).Chat(t.Context(), runtime.ChatRequest{Model: "gpt-image-1"}); err == nil {
		t.Fatal("chat on image model")
	}
	ref := runtime.ImageInput{ContentType: "image/png", Data: data}
	for _, req := range []runtime.ImageRequest{
		{Model: "gpt-image-2", Prompt: "undeclared"},
		{Model: "gpt-4o", Prompt: "chat"},
		{Model: "gpt-image-1", Prompt: "missing mask", Images: []runtime.ImageInput{ref}, Studio: &runtime.StudioImageOptions{Mode: "mask"}},
		{Model: "gpt-image-1", Prompt: "bad mask", Images: []runtime.ImageInput{ref}, Mask: []byte("bad"), Studio: &runtime.StudioImageOptions{Mode: "mask"}},
		{Model: "gpt-image-1", Prompt: "layers", Images: []runtime.ImageInput{ref}, Studio: &runtime.StudioImageOptions{Mode: "layers"}},
		{Model: "gpt-image-1", Prompt: "bad count", Studio: &runtime.StudioImageOptions{Mode: "generate", Count: 2}},
		{Model: "gpt-image-1", Prompt: "gif", Images: []runtime.ImageInput{{ContentType: "image/gif", Data: []byte("GIF89a")}}},
	} {
		if _, err := rt.(runtime.ImageRuntime).GenerateImage(t.Context(), req); err == nil {
			t.Error("accepted", req.Prompt)
		}
	}
	cfg.Kind = runtime.KindOpenAICompatible
	cfg.BaseURL = "https://example.invalid/v1"
	other, err := New(cfg, runtime.Dependencies{HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, ok := other.(runtime.ImageRuntime); ok {
		t.Fatal("compatible runtime unexpectedly supports Images API")
	}
}
