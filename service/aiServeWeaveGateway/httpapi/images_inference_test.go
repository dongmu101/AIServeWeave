package httpapi_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
)

var (
	fakePNG  = []byte("\x89PNG\r\n\x1a\n" + "png body")
	fakeJPEG = []byte("\xff\xd8\xff\xe0" + "jpeg body")
)

// imageSnapshot describes one runtime publishing model as an image model,
// taking reference images when edit is set.
func imageSnapshot(runtimeID, model string, edit bool) runtime.Snapshot {
	caps := runtime.CapabilitySet{runtime.CapabilityImageGeneration: {Level: runtime.SupportSupported}}
	if edit {
		caps[runtime.CapabilityImageEdit] = runtime.CapabilityEvidence{Level: runtime.SupportSupported}
	}
	return runtime.Snapshot{
		Descriptor: runtime.Descriptor{ID: runtimeID, Kind: runtime.KindOllama, BaseURL: "http://127.0.0.1:11434", MaxConcurrent: 4},
		State:      runtime.StateHealthy,
		Discovery:  runtime.Discovery{Models: []runtime.Model{{ID: model, Capabilities: caps}}},
	}
}

// imageNode is a fake node that records the image requests it receives,
// after they crossed the tunnel, and answers each with fakePNG.
type imageNode struct {
	mu  sync.Mutex
	got []runtime.ImageRequest
}

func (n *imageNode) handle(req *tunnelv1.RequestHeaders, _ [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
	if req.GetOperation() != tunnelv1.Operation_OPERATION_IMAGE_GENERATE {
		return errors.New("unsupported operation")
	}
	in, err := tunnelwire.UnmarshalImageRequest(req.GetPayload())
	if err != nil {
		return err
	}
	n.mu.Lock()
	n.got = append(n.got, in)
	n.mu.Unlock()
	meta, err := tunnelwire.MarshalImageEvent(runtime.ImageEvent{Meta: &runtime.ImageMeta{ContentType: "image/png", Size: int64(len(fakePNG)), RevisedPrompt: "revised"}})
	if err != nil {
		return err
	}
	if err := reply(gatewaytest.DataFrame(meta)); err != nil {
		return err
	}
	data, err := tunnelwire.MarshalImageEvent(runtime.ImageEvent{Data: fakePNG})
	if err != nil {
		return err
	}
	return reply(gatewaytest.DataFrame(data))
}

func (n *imageNode) requests() []runtime.ImageRequest {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]runtime.ImageRequest(nil), n.got...)
}

func connectImageNode(t *testing.T, h *gatewaytest.Harness, edit bool) *imageNode {
	t.Helper()
	node := &imageNode{}
	connectNode(t, h, "node-img", "codex-1", imageSnapshot("codex-1", "codex-image", edit), node.handle)
	return node
}

// decodeImageAnswer checks a 200 b64_json answer carrying fakePNG.
func decodeImageAnswer(t *testing.T, resp *http.Response) {
	t.Helper()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", resp.StatusCode, body)
	}
	var got struct {
		Data []struct {
			B64JSON       string `json:"b64_json"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data) != 1 || got.Data[0].RevisedPrompt != "revised" {
		t.Fatalf("data = %+v", got.Data)
	}
	if image, _ := base64.StdEncoding.DecodeString(got.Data[0].B64JSON); !bytes.Equal(image, fakePNG) {
		t.Fatalf("image = %q, want fakePNG", image)
	}
}

// errorCode reads an OpenAI error answer's status and code.
func errorCode(t *testing.T, resp *http.Response) (int, string, string) {
	t.Helper()
	var got struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	body, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(body, &got)
	return resp.StatusCode, got.Error.Code, got.Error.Message
}

func postImageJSON(t *testing.T, url string, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestImagesGenerationsPassesSizeToAnImageModelAsAHint(t *testing.T) {
	for _, tt := range []struct{ size, want string }{{"1536x1024", "1536x1024"}, {"auto", ""}, {"", ""}} {
		t.Run(tt.size, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{})
			node := connectImageNode(t, h, false)
			body := `{"model":"codex-image","prompt":"a fox"`
			if tt.size != "" {
				body += `,"size":"` + tt.size + `"`
			}
			decodeImageAnswer(t, postImageJSON(t, srv.URL+"/v1/images/generations", body+"}"))
			got := node.requests()
			if len(got) != 1 || got[0].Size != tt.want || got[0].Prompt != "a fox" || len(got[0].Images) != 0 {
				t.Fatalf("node got %+v, want size %q and no images", got, tt.want)
			}
		})
	}
}

func TestImagesGenerationsRefusesWhatAnImageModelCannotTake(t *testing.T) {
	for _, tt := range []struct {
		name, body, code string
	}{
		{"malformed size", `{"model":"codex-image","prompt":"a fox","size":"big"}`, "invalid_request"},
		{"size over the bound", `{"model":"codex-image","prompt":"a fox","size":"16385x16"}`, "invalid_request"},
		{"quality", `{"model":"codex-image","prompt":"a fox","quality":"hd"}`, "unsupported_parameter"},
		{"n", `{"model":"codex-image","prompt":"a fox","n":2}`, "unsupported_parameter"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{})
			node := connectImageNode(t, h, false)
			status, code, _ := errorCode(t, postImageJSON(t, srv.URL+"/v1/images/generations", tt.body))
			if status != http.StatusBadRequest || code != tt.code {
				t.Fatalf("got %d %q, want 400 %q", status, code, tt.code)
			}
			if len(node.requests()) != 0 {
				t.Fatal("a refused request reached the node")
			}
		})
	}
}

// editPart is one multipart part of an edit request: a file when file is set.
type editPart struct {
	name, value string
	file        []byte
}

func postEdit(t *testing.T, url string, parts []editPart) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for i, p := range parts {
		if p.file != nil {
			w, err := mw.CreateFormFile(p.name, "ref-"+strconv.Itoa(i)+".bin")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write(p.file)
			continue
		}
		if err := mw.WriteField(p.name, p.value); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(url+"/v1/images/edits", mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestImagesEditsSendsTheReferenceImagesInOrder(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	node := connectImageNode(t, h, true)
	decodeImageAnswer(t, postEdit(t, srv.URL, []editPart{
		{name: "model", value: "codex-image"},
		{name: "prompt", value: "the cat, in watercolour"},
		{name: "image[]", file: fakeJPEG},
		{name: "image[]", file: fakePNG},
		{name: "size", value: "1024x1536"},
		{name: "user", value: "someone"},
	}))
	got := node.requests()
	if len(got) != 1 {
		t.Fatalf("node got %d requests, want 1", len(got))
	}
	in := got[0]
	if in.Model != "codex-image" || in.Prompt != "the cat, in watercolour" || in.Size != "1024x1536" {
		t.Fatalf("request = %+v", in)
	}
	if len(in.Images) != 2 || in.Images[0].ContentType != "image/jpeg" || !bytes.Equal(in.Images[0].Data, fakeJPEG) ||
		in.Images[1].ContentType != "image/png" || !bytes.Equal(in.Images[1].Data, fakePNG) {
		t.Fatalf("images = %+v, want the JPEG then the PNG", in.Images)
	}
}

func TestImagesEditsAcceptsAPlainImageField(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	node := connectImageNode(t, h, true)
	decodeImageAnswer(t, postEdit(t, srv.URL, []editPart{
		{name: "model", value: "codex-image"}, {name: "prompt", value: "a fox"}, {name: "image", file: fakePNG},
	}))
	if got := node.requests(); len(got) != 1 || len(got[0].Images) != 1 || got[0].Size != "" {
		t.Fatalf("node got %+v", got)
	}
}

func TestImagesEditsRefusesAnImageModelWithoutImageEdit(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	node := connectImageNode(t, h, false)
	status, code, message := errorCode(t, postEdit(t, srv.URL, []editPart{
		{name: "model", value: "codex-image"}, {name: "prompt", value: "a fox"}, {name: "image", file: fakePNG},
	}))
	if status != http.StatusBadRequest || code != "unsupported_parameter" || !strings.Contains(message, "image") {
		t.Fatalf("got %d %q %q, want 400 unsupported_parameter about image", status, code, message)
	}
	if len(node.requests()) != 0 {
		t.Fatal("the request reached a node that would drop the images")
	}
}

func TestImagesEditsRejectsBadBodies(t *testing.T) {
	base := func(extra ...editPart) []editPart {
		return append([]editPart{{name: "model", value: "codex-image"}, {name: "prompt", value: "a fox"}}, extra...)
	}
	many := base()
	for range runtime.MaxImageInputs + 1 {
		many = append(many, editPart{name: "image[]", file: fakePNG})
	}
	big := bytes.Repeat([]byte{0}, runtime.MaxImageInputBytes/2+1)
	tests := []struct {
		name  string
		parts []editPart
		code  string
	}{
		{"no image", base(), "invalid_request"},
		{"no model", []editPart{{name: "prompt", value: "a fox"}, {name: "image", file: fakePNG}}, "invalid_request"},
		{"no prompt", []editPart{{name: "model", value: "codex-image"}, {name: "image", file: fakePNG}}, "invalid_request"},
		{"not an image", base(editPart{name: "image", file: []byte("plain text")}), "invalid_request"},
		{"too many images", many, "invalid_request"},
		{"over the byte bound", base(editPart{name: "image[]", file: append(append([]byte{}, fakePNG...), big...)}, editPart{name: "image[]", file: append(append([]byte{}, fakePNG...), big...)}), "invalid_request"},
		{"mask", base(editPart{name: "image", file: fakePNG}, editPart{name: "mask", file: fakePNG}), "unsupported_parameter"},
		{"unknown field", base(editPart{name: "image", file: fakePNG}, editPart{name: "seed", value: "1"}), "unsupported_parameter"},
		{"n=2", base(editPart{name: "image", file: fakePNG}, editPart{name: "n", value: "2"}), "unsupported_parameter"},
		{"output_format", base(editPart{name: "image", file: fakePNG}, editPart{name: "output_format", value: "webp"}), "unsupported_parameter"},
		{"malformed size", base(editPart{name: "image", file: fakePNG}, editPart{name: "size", value: "wide"}), "invalid_request"},
		{"repeated prompt", base(editPart{name: "image", file: fakePNG}, editPart{name: "prompt", value: "again"}), "invalid_request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{})
			node := connectImageNode(t, h, true)
			status, code, message := errorCode(t, postEdit(t, srv.URL, tt.parts))
			if status != http.StatusBadRequest || code != tt.code {
				t.Fatalf("got %d %q (%s), want 400 %q", status, code, message, tt.code)
			}
			if len(node.requests()) != 0 {
				t.Fatal("a refused request reached the node")
			}
		})
	}
}

func TestImagesEditsRequiresMultipart(t *testing.T) {
	srv, _ := newServer(t, httpapi.Config{})
	status, code, _ := errorCode(t, postImageJSON(t, srv.URL+"/v1/images/edits", `{"model":"codex-image","prompt":"a fox"}`))
	if status != http.StatusBadRequest || code != "invalid_request" {
		t.Fatalf("got %d %q, want 400 invalid_request", status, code)
	}
}
