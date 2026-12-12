package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"testing"
	"time"

	v1 "AIServeWeave/api/proto/tunnel/v1"
	ip "AIServeWeave/common/imageproject"
	"AIServeWeave/common/objectstore"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
)

func TestStudioImageLayerRoundTrip(t *testing.T) {
	for _, mode := range []string{"layers", "upscale", "svg"} {
		t.Run(mode, func(t *testing.T) { testStudioImageRoundTrip(t, mode) })
	}
}
func testStudioImageRoundTrip(t *testing.T, mode string) {
	storage, err := objectstore.NewLocal(objectstore.LocalConfig{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv, h := newServer(t, httpapi.Config{StudioFlows: projectFlowStore{newFakeFlowStore()}, FileRegistry: projectFileRegistry{}, StudioSessions: acceptingSessions(), ArtifactStorage: storage})
	snap := imageSnapshot("remote-img", runtime.APIMartModel, true)
	snap.Descriptor.Kind = runtime.KindAPIMart
	snap.Discovery.Models[0].Capabilities[runtime.CapabilityImageStudio] = runtime.CapabilityEvidence{Level: runtime.SupportSupported}
	connectNode(t, h, "node-img", "remote-img", snap, func(header *v1.RequestHeaders, chunks [][]byte, reply func(*v1.AgentFrame) error) error {
		r, e := tunnelwire.ReadStudioImage(header.Payload, bytes.NewReader(bytes.Join(chunks, nil)))
		if e != nil || r.Studio.Mode != mode || mode != "layers" && r.Prompt != "" || len(r.Images) != 1 || !bytes.Equal(r.Images[0].Data, fakePNG) {
			t.Errorf("bad request %v", e)
			return e
		}
		n := 2
		if mode == "upscale" {
			n = 1
		}
		for i := range n {
			typ := "image/png"
			if mode == "svg" && i == 0 {
				typ = "image/svg+xml"
			}
			for _, ev := range []runtime.ImageEvent{{Meta: &runtime.ImageMeta{ContentType: typ, Size: int64(len(fakePNG))}}, {Data: fakePNG}} {
				payload, e := tunnelwire.MarshalStudioImageEvent(ev)
				if e != nil {
					return e
				}
				if e = reply(gatewaytest.DataFrame(payload)); e != nil {
					return e
				}
			}
		}
		return nil
	})
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	prompt := ""
	if mode == "layers" {
		prompt = "separate"
	}
	form.WriteField("request", `{"kind":"image","params":{"model":"gemini-nano-banana-3","prompt":"`+prompt+`","studio":{"mode":"`+mode+`","resolution":"2K"}}}`)
	f, _ := form.CreateFormFile("ref_1", "src.png")
	f.Write(fakePNG)
	form.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/studio/v1/generations", &b)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+goodSession)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 202 {
		t.Fatalf("start %d %s", resp.StatusCode, raw)
	}
	var run struct {
		ID, Status string
		Steps      []struct{ Outputs map[string]string }
	}
	if err = json.Unmarshal(raw, &run); err != nil {
		t.Fatal(err)
	}
	for range 150 {
		_, raw = studioDo(t, "GET", srv.URL+"/studio/v1/runs/"+run.ID, "")
		if err = json.Unmarshal(raw, &run); err != nil {
			t.Fatal(err)
		}
		if run.Status != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	want := 2
	if mode == "upscale" {
		want = 1
	}
	for _, s := range run.Steps {
		var artifacts []map[string]string
		if json.Unmarshal([]byte(s.Outputs["artifacts"]), &artifacts) == nil && len(artifacts) == want && run.Status == "succeeded" {
			for _, art := range artifacts {
				req, _ = http.NewRequest("GET", srv.URL+"/studio/v1/runs/"+run.ID+"/artifacts/"+art["artifact_id"], nil)
				req.Header.Set("Authorization", "Bearer "+goodSession)
				res, e := http.DefaultClient.Do(req)
				if e != nil {
					t.Fatal(e)
				}
				data, _ := io.ReadAll(res.Body)
				res.Body.Close()
				ref, _ := json.Marshal(map[string]string{"run_id": run.ID, "artifact_id": art["artifact_id"]})
				root := srv.URL + "/studio/v1/image-projects/ip_test/assets"
				result, buf := studioDo(t, "POST", root, string(ref))
				var asset struct{ ID string }
				if result.StatusCode != 201 || json.Unmarshal(buf, &asset) != nil || asset.ID == "" {
					t.Fatalf("copy %d %s", result.StatusCode, buf)
				}
				check, _ := http.NewRequest("GET", root+"/"+asset.ID, nil)
				check.Header.Set("Authorization", "Bearer "+goodSession)
				saved, err := http.DefaultClient.Do(check)
				if err != nil {
					t.Fatal(err)
				}
				copied, _ := io.ReadAll(saved.Body)
				saved.Body.Close()
				if saved.StatusCode != 200 || !bytes.Equal(copied, data) {
					t.Fatalf("saved asset %d: %s", saved.StatusCode, copied)
				}
				result, _ = studioDo(t, "POST", root, `{"run_id":"frn_unknown","artifact_id":"sart_unknown"}`)
				if result.StatusCode != 404 {
					t.Fatalf("foreign artifact: %d", result.StatusCode)
				}
				if !bytes.Equal(data, fakePNG) {
					t.Fatalf("artifact %d: %s", res.StatusCode, data)
				}
			}
			return
		}
	}
	t.Fatalf("missing layers %s", raw)
}

type projectFlowStore struct{ *fakeFlowStore }

func (projectFlowStore) ImageProject(_ context.Context, owner httpapi.StudioOwner, c ip.Command) (ip.Result, error) {
	if c.ID != "ip_test" || owner.UserID == "" || owner.TenantID == "" {
		return ip.Result{}, httpapi.ErrStudioNotFound
	}
	return ip.Result{Project: &ip.Project{ID: c.ID}}, nil
}

type projectFileRegistry struct{}

func (projectFileRegistry) RegisterFile(context.Context, httpapi.FileRecord) error { return nil }
func (projectFileRegistry) CompleteFile(context.Context, string, int64, string, string) error {
	return nil
}
func (projectFileRegistry) DeleteFile(context.Context, string) error { return nil }
func (projectFileRegistry) ListFiles(context.Context, httpapi.FileQuery) ([]httpapi.StoredFile, error) {
	return nil, nil
}
