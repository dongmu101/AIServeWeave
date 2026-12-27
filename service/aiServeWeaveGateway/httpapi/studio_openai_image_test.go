package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	v1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/objectstore"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/hosted"
	"AIServeWeave/service/aiServeWeaveAgent/tunnel"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
	"AIServeWeave/service/aiServeWeaveGateway/tunnelserver"
)

type imageManager struct {
	runtime.Manager
	rt runtime.Runtime
}

func (m imageManager) Get(id string) (runtime.Runtime, bool) { return m.rt, id == m.rt.Descriptor().ID }

type imageSink func(*v1.AgentFrame) error

func (s imageSink) Headers(string, int64) error { return fmt.Errorf("unexpected image headers") }
func (s imageSink) Data(b []byte) error         { return s(gatewaytest.DataFrame(b)) }

type imageUpstream func(*http.Request) (*http.Response, error)

func (f imageUpstream) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// Exercise the Studio handler, scheduler, tunnel codecs, Agent dispatcher,
// hosted adapter and artifact download without a listener or live API key.
func TestStudioOpenAIImages(t *testing.T) {
	for _, mode := range []string{"generate", "batch", "edit", "mask", "canvas"} {
		t.Run(mode, func(t *testing.T) { studioOpenAIImage(t, mode) })
	}
}

func studioOpenAIImage(t *testing.T, mode string) {
	var src bytes.Buffer
	im := image.NewGray(image.Rect(0, 0, 2, 1))
	im.SetGray(0, 0, color.Gray{Y: 255})
	if err := png.Encode(&src, im); err != nil {
		t.Fatal(err)
	}
	var paid atomic.Int32
	upstream := imageUpstream(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.Host != "api.openai.com" || r.Header.Get("Authorization") != "Bearer simulated-key" {
			t.Error("unexpected host or auth")
		}
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"gpt-image-2"},{"id":"gpt-4o"}]}`)
			return w.Result(), nil
		}
		paid.Add(1)
		if mode == "generate" || mode == "canvas" || mode == "batch" {
			if r.URL.Path != "/v1/images/generations" {
				t.Error(r.URL.Path)
			}
		} else {
			if r.URL.Path != "/v1/images/edits" || r.ParseMultipartForm(1<<20) != nil || len(r.MultipartForm.File["image[]"]) != 1 || (len(r.MultipartForm.File["mask"]) == 1) != (mode == "mask") {
				t.Error("invalid edit")
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": src.Bytes()}}})
		return w.Result(), nil
	})
	rt, err := hosted.New(runtime.Config{ID: "img", Kind: runtime.KindOpenAI, APIKey: "simulated-key"}, runtime.Dependencies{HTTPClient: &http.Client{Transport: upstream}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rt.Close() })
	d, err := rt.Discover(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	dispatcher, err := tunnel.NewDispatcher(tunnel.DispatchConfig{Manager: imageManager{rt: rt}, Clock: h.Clock})
	if err != nil {
		t.Fatal(err)
	}
	snap := runtime.Snapshot{Descriptor: rt.Descriptor(), State: runtime.StateHealthy, Discovery: d}
	handle := func(header *v1.RequestHeaders, chunks [][]byte, reply func(*v1.AgentFrame) error) error {
		ch := make(chan []byte, len(chunks))
		for _, chunk := range chunks {
			ch <- chunk
		}
		close(ch)
		return dispatcher.Handle(context.Background(), &tunnel.Request{ID: "image-test", Class: v1.SlotClass_SLOT_CLASS_INFERENCE, Headers: header, Body: ch}, imageSink(reply))
	}
	// Each concurrent image node needs an available tunnel slot.
	handlers := []gatewaytest.SlotHandler{handle}
	if mode == "batch" {
		handlers = append(handlers, handle)
	}
	h.ConnectWithLabels(t, "node-img", "img", nil, snap, handlers...)
	storage, err := objectstore.NewLocal(objectstore.LocalConfig{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	front := httpapi.New(sched, httpapi.Config{StudioFlows: projectFlowStore{newFakeFlowStore()}, FileRegistry: projectFileRegistry{}, StudioSessions: acceptingSessions(), ArtifactStorage: storage})
	t.Cleanup(front.Close)
	call := func(method, path, typ string, body io.Reader, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/studio/v1/"+path, body)
		req.Header.Set("Authorization", "Bearer "+goodSession)
		req.Header.Set("Content-Type", typ)
		w := httptest.NewRecorder()
		front.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	catalog := string(call("GET", "image-models", "", nil, 200))
	if !strings.Contains(catalog, `"provider":"openai"`) || !strings.Contains(catalog, `"modes":["generate","mask"]`) || !strings.Contains(catalog, `"reference_images":true`) || strings.Contains(catalog, "gpt-4o") || strings.Contains(catalog, "simulated-key") {
		t.Fatal(catalog)
	}
	call("POST", "generations", "application/json", strings.NewReader(`{"kind":"image","params":{"model":"gpt-image-2","prompt":"sky","studio":{"mode":"generate","background":"transparent"}}}`), 400)
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	params := map[string]any{"model": "gpt-image-2", "prompt": "sky"}
	want := 1
	if mode == "batch" {
		want = 2
		params["count"] = want
	} else if mode == "mask" {
		params["studio"] = map[string]any{"mode": "mask"}
	} else if mode == "canvas" {
		params["studio"] = map[string]any{"mode": "generate", "resolution": "2K", "ratio": "1:1", "count": 1}
	}
	raw, _ := json.Marshal(map[string]any{"kind": "image", "params": params})
	mw.WriteField("request", string(raw))
	if mode == "edit" || mode == "mask" {
		f, _ := mw.CreateFormFile("ref_1", "original.png")
		f.Write(src.Bytes())
	}
	if mode == "mask" {
		f, _ := mw.CreateFormFile("mask", "mask.png")
		f.Write(src.Bytes())
	}
	mw.Close()
	raw = call("POST", "generations", mw.FormDataContentType(), &form, 202)
	var run struct {
		ID, Status string
		Steps      []struct{ Outputs map[string]string }
	}
	for range 200 {
		if err := json.Unmarshal(raw, &run); err != nil {
			t.Fatal(err)
		}
		if run.Status != "running" && run.Status != "pending" {
			break
		}
		time.Sleep(10 * time.Millisecond)
		raw = call("GET", "runs/"+run.ID, "", nil, 200)
	}
	if run.Status != "succeeded" || int(paid.Load()) != want {
		t.Fatalf("paid calls %d: %s", paid.Load(), raw)
	}
	downloads := make(map[string]bool)
	for _, step := range run.Steps {
		id := step.Outputs["image"]
		if mode == "mask" || mode == "canvas" {
			var artifacts []map[string]string
			if json.Unmarshal([]byte(step.Outputs["artifacts"]), &artifacts) == nil && len(artifacts) == 1 {
				id = artifacts[0]["artifact_id"]
			} else {
				continue
			}
		}
		if id != "" {
			got := call("GET", "runs/"+run.ID+"/artifacts/"+id, "", nil, 200)
			if !bytes.Equal(got, src.Bytes()) {
				t.Fatal("artifact mismatch")
			}
			downloads[id] = true
		}
	}
	if len(downloads) != want {
		t.Fatalf("downloaded %d distinct outputs, want %d: %s", len(downloads), want, raw)
	}
}
