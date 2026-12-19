//go:build darwin || linux || windows

package codexcli

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

// Minimal byte prefixes that http.DetectContentType recognises.
// http.DetectContentType 能识别的最小字节前缀。
var (
	fixturePNG  = append([]byte("\x89PNG\r\n\x1a\n"), "fixture png"...)
	fixtureJPEG = append([]byte("\xff\xd8\xff"), "fixture jpeg"...)
	fixtureGIF  = []byte("GIF89a fixture gif")
	fixtureWebP = []byte("RIFF\x00\x00\x00\x00WEBPVP8 fixture webp")
)

// imageRecord is what the image fixture saw: the thread and turn
// parameters, the bytes of every localImage input, and its working directory.
// imageRecord 是生图测试桩看到的内容：线程与回合参数、每个 localImage 输入的字节，
// 以及它的工作目录。
type imageRecord struct {
	Dir    string            `json:"dir"`
	Thread json.RawMessage   `json:"thread"`
	Input  []json.RawMessage `json:"input"`
	Files  [][]byte          `json:"files"`
}

// imageFixture is an offline app-server for image turns. Modes: "image"
// reports every reference as read, "image-legacy" omits inputImages,
// "image-moved" reports the references under other paths with their real
// digests; "image-elsewhere" adds a file it was not given, "image-tampered"
// reports a reference's own path with another digest, "image-no-sha" and
// "image-upper-sha" report a missing or upper-case digest.
//
// imageFixture 是生图回合的离线 app-server。模式："image" 报告读取了全部参考图，
// "image-legacy" 不带 inputImages，"image-moved" 以别的路径和真实摘要报告参考图；
// "image-elsewhere" 额外报告一个未交给它的文件，"image-tampered" 以参考图自己的路径
// 报告另一个摘要，"image-no-sha" 与 "image-upper-sha" 报告缺失或大写的摘要。
func imageFixture(mode string) {
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	send := func(v any) {
		if enc.Encode(v) != nil {
			os.Exit(2)
		}
	}
	var record imageRecord
	record.Dir, _ = os.Getwd()
	for {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if dec.Decode(&msg) != nil {
			return
		}
		switch msg.Method {
		case "initialized":
		case "initialize":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"userAgent": "fixture"}})
		case "account/read":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"account": map[string]string{"type": "chatgpt"}}})
		case "modelProvider/capabilities/read":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"imageGeneration": true}})
		case "config/read":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"config": map[string]any{}}})
		case "thread/start":
			record.Thread = msg.Params
			send(map[string]any{"id": msg.ID, "result": map[string]any{"thread": map[string]string{"id": "thread-image"}, "instructionSources": []string{}}})
		case "turn/start":
			var params struct {
				Input []json.RawMessage `json:"input"`
			}
			_ = json.Unmarshal(msg.Params, &params)
			record.Input = params.Input
			inputs := []map[string]string{}
			for _, raw := range params.Input {
				var item struct{ Type, Path string }
				_ = json.Unmarshal(raw, &item)
				if item.Type != "localImage" {
					continue
				}
				data, err := os.ReadFile(item.Path)
				if err != nil {
					os.Exit(3)
				}
				record.Files = append(record.Files, data)
				sum := sha256.Sum256(data)
				inputs = append(inputs, map[string]string{"path": item.Path, "sha256": hex.EncodeToString(sum[:])})
			}
			raw, _ := json.Marshal(record)
			if os.WriteFile(os.Getenv("AISW_CODEX_IMAGE_RECORD"), raw, 0o600) != nil {
				os.Exit(4)
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"turn": map[string]string{"id": "turn-image"}}})
			item := map[string]any{"id": "ig1", "type": "imageGeneration", "status": "completed", "revisedPrompt": "a revised fox", "result": base64.StdEncoding.EncodeToString(fixturePNG)}
			switch mode {
			case "image":
				item["inputImages"] = inputs
			case "image-elsewhere":
				item["inputImages"] = append(inputs, map[string]string{"path": filepath.Join(record.Dir, "elsewhere.png"), "sha256": strings.Repeat("0", 64)})
			case "image-moved", "image-tampered", "image-no-sha", "image-upper-sha":
				for _, input := range inputs {
					switch mode {
					case "image-moved":
						input["path"] = filepath.Join("/elsewhere", filepath.Base(input["path"]))
					case "image-tampered":
						sum := sha256.Sum256([]byte("other bytes"))
						input["sha256"] = hex.EncodeToString(sum[:])
					case "image-no-sha":
						delete(input, "sha256")
					case "image-upper-sha":
						input["sha256"] = strings.ToUpper(input["sha256"])
					}
				}
				item["inputImages"] = inputs
			}
			send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "thread-image", "turnId": "turn-image", "item": item}})
			send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "thread-image", "turn": map[string]string{"id": "turn-image", "status": "completed"}}})
		default:
			send(map[string]any{"id": msg.ID, "error": map[string]any{"code": -32601, "message": "unexpected method"}})
		}
	}
}

// imageRuntime returns a runtime whose app-server is imageFixture in mode,
// and the file the fixture records into.
// imageRuntime 返回 app-server 为指定模式 imageFixture 的运行时，以及测试桩写入记录的文件。
func imageRuntime(t *testing.T, mode string) (*Runtime, string) {
	t.Helper()
	r := fixtureRuntime(t)
	record := filepath.Join(t.TempDir(), "record.json")
	r.env = append(os.Environ(), "AISW_CODEX_FIXTURE="+mode, "AISW_CODEX_IMAGE_RECORD="+record, "CODEX_HOME="+t.TempDir())
	return r, record
}

func readImageStream(t *testing.T, s runtime.Stream[runtime.ImageEvent]) (runtime.ImageMeta, []byte) {
	t.Helper()
	defer s.Close()
	first, err := s.Recv()
	if err != nil || first.Meta == nil {
		t.Fatalf("first=%+v error=%v, want metadata", first, err)
	}
	var data bytes.Buffer
	for {
		event, err := s.Recv()
		if err == io.EOF {
			return *first.Meta, data.Bytes()
		}
		if err != nil {
			t.Fatal(err)
		}
		data.Write(event.Data)
	}
}

// TestGenerateImageReferencesAndSizeHint checks that reference images reach
// app-server as localImage inputs before the text, with their exact bytes,
// that the size becomes a hint in the text, and that the files are gone
// once the request returns.
//
// TestGenerateImageReferencesAndSizeHint 检查参考图以 localImage 输入、按原字节、排在
// 文本之前到达 app-server，尺寸成为文本中的提示，且请求返回后文件已被删除。
func TestGenerateImageReferencesAndSizeHint(t *testing.T) {
	for _, mode := range []string{"image", "image-legacy", "image-moved"} {
		t.Run(mode, func(t *testing.T) {
			r, recordPath := imageRuntime(t, mode)
			images := []runtime.ImageInput{{ContentType: "image/png", Data: fixturePNG}, {ContentType: "image/jpeg", Data: fixtureJPEG}, {ContentType: "image/gif", Data: fixtureGIF}, {ContentType: "image/webp", Data: fixtureWebP}}
			s, err := r.GenerateImage(t.Context(), runtime.ImageRequest{Model: ImageModelID, Prompt: "a fox like these", Size: "1536x1024", Images: images})
			if err != nil {
				t.Fatal(err)
			}
			meta, data := readImageStream(t, s)
			if !bytes.Equal(data, fixturePNG) || meta.ContentType != "image/png" || meta.RevisedPrompt != "a revised fox" {
				t.Fatalf("meta=%+v bytes=%q, want the fixture PNG", meta, data)
			}
			raw, err := os.ReadFile(recordPath)
			if err != nil {
				t.Fatal(err)
			}
			var record imageRecord
			if err := json.Unmarshal(raw, &record); err != nil {
				t.Fatal(err)
			}
			if len(record.Input) != len(images)+1 || len(record.Files) != len(images) {
				t.Fatalf("input=%d files=%d, want %d images then text", len(record.Input), len(record.Files), len(images))
			}
			exts := []string{".png", ".jpg", ".gif", ".webp"}
			for i, image := range images {
				var item struct{ Type, Path string }
				_ = json.Unmarshal(record.Input[i], &item)
				if item.Type != "localImage" || !filepath.IsAbs(item.Path) || filepath.Ext(item.Path) != exts[i] || !strings.HasPrefix(filepath.Base(item.Path), "reference-") {
					t.Fatalf("input[%d]=%s, want an absolute localImage named by position and type", i, record.Input[i])
				}
				if !bytes.Equal(record.Files[i], image.Data) {
					t.Fatalf("file[%d]=%q, want %q", i, record.Files[i], image.Data)
				}
				if _, err := os.Stat(item.Path); !os.IsNotExist(err) {
					t.Fatalf("reference stat error=%v, want removed", err)
				}
			}
			var text struct{ Type, Text string }
			_ = json.Unmarshal(record.Input[len(images)], &text)
			if text.Type != "text" || text.Text != "a fox like these\n\n"+runtime.ImageSizeHint("1536x1024") {
				t.Fatalf("text=%+v, want the prompt and the size hint", text)
			}
			var thread struct {
				Developer string `json:"developerInstructions"`
				Sandbox   string `json:"sandbox"`
			}
			if json.Unmarshal(record.Thread, &thread) != nil || thread.Developer != imageDeveloperInstructions || thread.Sandbox != "read-only" {
				t.Fatalf("thread=%s, want image instructions and a read-only sandbox", record.Thread)
			}
			if _, err := os.Stat(record.Dir); !os.IsNotExist(err) {
				t.Fatalf("workdir stat error=%v, want removed", err)
			}
		})
	}
}

// TestGenerateImageWithoutReferencesSendsOnlyText keeps the plain request
// unchanged: one text input, the prompt alone.
// TestGenerateImageWithoutReferencesSendsOnlyText 保持普通请求不变：只有一个文本输入，
// 内容就是提示词。
func TestGenerateImageWithoutReferencesSendsOnlyText(t *testing.T) {
	r, recordPath := imageRuntime(t, "image")
	s, err := r.GenerateImage(t.Context(), runtime.ImageRequest{Model: ImageModelID, Prompt: "a fox"})
	if err != nil {
		t.Fatal(err)
	}
	readImageStream(t, s)
	raw, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	var record imageRecord
	_ = json.Unmarshal(raw, &record)
	if len(record.Input) != 1 || string(record.Input[0]) != `{"text":"a fox","type":"text"}` {
		t.Fatalf("input=%s, want the prompt as the only input", record.Input)
	}
}

// TestGenerateImageRejectsForeignInputImages fails a turn whose image tool
// reports reading content this request did not write, whatever the path.
// TestGenerateImageRejectsForeignInputImages 让生图工具报告读取了非本次请求写入内容的
// 回合失败，无论路径如何。
func TestGenerateImageRejectsForeignInputImages(t *testing.T) {
	png := []runtime.ImageInput{{ContentType: "image/png", Data: fixturePNG}}
	for _, tc := range []struct {
		mode   string
		images []runtime.ImageInput
	}{
		{"image-elsewhere", nil}, {"image-elsewhere", png}, {"image-tampered", png}, {"image-no-sha", png}, {"image-upper-sha", png},
	} {
		r, _ := imageRuntime(t, tc.mode)
		images := tc.images
		s, err := r.GenerateImage(t.Context(), runtime.ImageRequest{Model: ImageModelID, Prompt: "a fox", Images: images})
		if s != nil {
			s.Close()
			t.Fatal("stream returned, want nil")
		}
		var rtErr *runtime.RuntimeError
		if !errors.Is(err, ErrIsolation) || !errors.As(err, &rtErr) || rtErr.Code != runtime.ErrorUpstream {
			t.Fatalf("%s: error=%v, want an isolation failure reported upstream", tc.mode, err)
		}
	}
}

// TestGenerateImageRejectsInvalidRequests checks the size and reference
// image bounds before any process starts.
// TestGenerateImageRejectsInvalidRequests 在启动任何进程之前检查尺寸与参考图的上限。
func TestGenerateImageRejectsInvalidRequests(t *testing.T) {
	tooMany := make([]runtime.ImageInput, runtime.MaxImageInputs+1)
	for i := range tooMany {
		tooMany[i] = runtime.ImageInput{ContentType: "image/png", Data: fixturePNG}
	}
	big := append(append([]byte{}, fixturePNG...), make([]byte, runtime.MaxImageInputBytes)...)
	for _, tc := range []struct {
		name string
		req  runtime.ImageRequest
	}{
		{"size without x", runtime.ImageRequest{Size: "1024"}},
		{"size with zero side", runtime.ImageRequest{Size: "0x1024"}},
		{"size too large", runtime.ImageRequest{Size: "16385x1024"}},
		{"auto size", runtime.ImageRequest{Size: "auto"}},
		{"too many images", runtime.ImageRequest{Images: tooMany}},
		{"images too large", runtime.ImageRequest{Images: []runtime.ImageInput{{ContentType: "image/png", Data: big}}}},
		{"empty image", runtime.ImageRequest{Images: []runtime.ImageInput{{ContentType: "image/png"}}}},
		{"mislabelled image", runtime.ImageRequest{Images: []runtime.ImageInput{{ContentType: "image/jpeg", Data: fixturePNG}}}},
		{"unsupported image", runtime.ImageRequest{Images: []runtime.ImageInput{{ContentType: "image/bmp", Data: []byte("BM fixture")}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, recordPath := imageRuntime(t, "image")
			tc.req.Model, tc.req.Prompt = ImageModelID, "a fox"
			s, err := r.GenerateImage(t.Context(), tc.req)
			if s != nil {
				s.Close()
				t.Fatal("stream returned, want nil")
			}
			if !errors.Is(err, ErrConfig) {
				t.Fatalf("error=%v, want ErrConfig", err)
			}
			if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
				t.Fatalf("record stat error=%v, want no app-server started", err)
			}
		})
	}
}

// TestImageModelPublishesImageEdit checks that the image model, and the
// runtime once it is published, carry image_edit, while chat models do not.
// TestImageModelPublishesImageEdit 检查图像模型及发布它之后的运行时带有 image_edit，
// 而对话模型没有。
func TestImageModelPublishesImageEdit(t *testing.T) {
	image := imageCapabilities()
	for _, c := range []runtime.Capability{runtime.CapabilityImageGeneration, runtime.CapabilityImageEdit} {
		if got := image.Resolve(c).Level; got != runtime.SupportSupported {
			t.Errorf("image model %s=%s, want supported", c, got)
		}
		if got := capabilities().Resolve(c).Level; got != runtime.SupportUnsupported {
			t.Errorf("chat model %s=%s, want unsupported", c, got)
		}
		if got := runtimeCapabilities([]runtime.Model{{ID: "gpt-5"}}).Resolve(c).Level; got != runtime.SupportUnsupported {
			t.Errorf("runtime without image model %s=%s, want unsupported", c, got)
		}
		withImage := runtimeCapabilities([]runtime.Model{{ID: "gpt-5"}, {ID: ImageModelID}})
		if got := withImage.Resolve(c); got.Level != runtime.SupportSupported || got.Source != image.Resolve(runtime.CapabilityImageGeneration).Source {
			t.Errorf("runtime with image model %s=%+v, want supported from the same source as image_generation", c, got)
		}
		if got := runtime.Intersect(withImage, capabilities()).Resolve(c).Level; got != runtime.SupportUnsupported {
			t.Errorf("chat model under image runtime %s=%s, want unsupported", c, got)
		}
	}
}
