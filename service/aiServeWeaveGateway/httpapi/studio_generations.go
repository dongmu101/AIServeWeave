package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"AIServeWeave/common/flowdef"
	"AIServeWeave/common/idgen"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/flow"
)

// Studio generations: one image or video made from a form, without a flow.
//
// POST /studio/v1/generations takes the medium and its parameters, builds a
// one-node definition from them (an input node, the generation node — or
// several parallel image nodes for more than one image — and an output
// node), and runs it like a flow run that belongs to no flow. The run is
// stored with its kind and that definition, so everything a run has works
// for it unchanged: GET /studio/v1/runs/{id}, its events, cancel and
// artifacts. GET /studio/v1/generations lists them by kind.
//
// The prompt goes in as a text input rather than into the node's template, so
// braces a user types are text and never references. Images for a video (a
// first frame, a last frame, reference images) and an image's reference
// images are image inputs, uploaded as multipart parts or reused from an
// earlier run exactly like a flow run's.
//
// Studio 生成：用表单生成一张图片或一段视频，不需要编排。
//
// POST /studio/v1/generations 接收媒体种类与参数，据此合成一份单节点定义（一个输入节点、
// 生成节点——多于一张图片时为若干并行的图像节点——与一个输出节点），像一次不属于任何编排的
// 编排运行那样运行它。运行连同种类与这份定义一起存下，因此运行的一切都原样可用：
// GET /studio/v1/runs/{id}、其事件、取消与产物。GET /studio/v1/generations 按种类列出。
//
// 提示词作为文本输入传入，而不是写进节点的模板，因此用户输入的花括号只是文字，永远不会被
// 当作引用。视频用到的图片（首帧、尾帧、参考图）与图像的参考图是 image 输入，与编排
// 运行完全一样以 multipart 分片上传，或复用更早运行的文件。

// Generation kinds. / 生成的种类。
const (
	studioGenerationImage = "image"
	studioGenerationVideo = "video"
)

// maxStudioImageCount bounds how many images one generation makes; each is
// its own node and its own model call.
// maxStudioImageCount 限制一次生成的图片数；每张图片是一个独立节点、一次独立的模型调用。
const maxStudioImageCount = 4

// Names in the definition a generation builds. / 生成所合成定义中的名称。
const (
	genInputNode  = "input"
	genOutputNode = "output"
	genVideoNode  = "video"
	genPrompt     = "prompt"
	genFirstFrame = "first_frame"
	genLastFrame  = "last_frame"
	genRefPrefix  = "ref_"
)

var genRefInput = regexp.MustCompile(`^ref_([1-9][0-9]?)$`)

// studioGenerationRequest is the JSON body of POST /studio/v1/generations,
// or its "request" field when images are uploaded with it. Inputs carries
// earlier runs' files to reuse, by image input name.
//
// studioGenerationRequest 是 POST /studio/v1/generations 的 JSON 请求体；带图片上传时是
// 其「request」字段。Inputs 按 image 输入名携带要复用的更早运行的文件。
type studioGenerationRequest struct {
	Kind   string                     `json:"kind"`
	Params json.RawMessage            `json:"params"`
	Inputs map[string]json.RawMessage `json:"inputs"`
}

// studioImageParams are an image generation's parameters. Count is the number
// of images, 1 when unset.
// studioImageParams 是图像生成的参数。Count 是图片数量，未设置时为 1。
type studioImageParams struct {
	Studio *runtime.StudioImageOptions `json:"studio,omitempty"`
	Model  string                      `json:"model"`
	Prompt string                      `json:"prompt"`
	Size   string                      `json:"size"`
	Count  int                         `json:"count"`
}

// studioVideoParams are a video generation's parameters; uploaded or reused
// images are inputs, not parameters, while linked references (http(s) URLs
// or Ark asset:// ids) are parameters, handed to Ark as they are.
// studioVideoParams 是视频生成的参数；上传或复用的图片是输入，不是参数；链接形式的参考
// （http(s) URL 或方舟 asset:// id）是参数，原样交给方舟。
type studioVideoParams struct {
	Model         string `json:"model"`
	Prompt        string `json:"prompt"`
	Resolution    string `json:"resolution"`
	Ratio         string `json:"ratio"`
	Duration      int    `json:"duration"`
	GenerateAudio *bool  `json:"generate_audio"`
	Watermark     *bool  `json:"watermark"`
	OutputFormat  string `json:"output_format"`

	ReferenceImageURLs []string `json:"reference_image_urls"`
	ReferenceVideoURLs []string `json:"reference_video_urls"`
	ReferenceAudioURLs []string `json:"reference_audio_urls"`
}

// genIssue is a problem with the parameters, located on params.<field>, or on
// params as a whole when field is empty.
// genIssue 是参数中的问题，定位到 params.<字段>；field 为空时定位到整个 params。
func genIssue(field, code, message string) flowdef.Issue {
	return flowdef.Issue{Field: strings.TrimSuffix("params."+field, "."), Code: flowdef.IssueCode(code), Message: message}
}

// decodeParams decodes raw strictly into out.
// decodeParams 把 raw 严格解码进 out。
func decodeParams(raw json.RawMessage, out any) error {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = json.RawMessage("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if decoder.More() {
		return errors.New("trailing data")
	}
	return nil
}

// generationImages returns the image inputs a generation is given, in slot
// order: first frame, last frame (a video's only), then reference images by
// number. A name that is no slot is left for the input check to refuse.
//
// generationImages 按槽位顺序返回一次生成收到的 image 输入：首帧、尾帧（仅视频有），
// 然后按编号排列的参考图。不是槽位的名称留给输入检查去拒绝。
func generationImages(req studioGenerationRequest, form *studioRunForm) (first, last bool, refs []string) {
	given := map[string]bool{}
	for name, raw := range req.Inputs {
		if v := bytes.TrimSpace(raw); len(v) > 0 && !bytes.Equal(v, []byte("null")) {
			given[name] = true
		}
	}
	if form != nil {
		for name := range form.form.File {
			given[name] = true
		}
	}
	nums := []int{}
	for name := range given {
		if m := genRefInput.FindStringSubmatch(name); m != nil {
			n, _ := strconv.Atoi(m[1])
			nums = append(nums, n)
		}
	}
	for n := 1; n <= 99; n++ {
		for _, got := range nums {
			if got == n {
				refs = append(refs, genRefPrefix+strconv.Itoa(n))
			}
		}
	}
	return given[genFirstFrame], given[genLastFrame], refs
}

// buildGeneration builds the definition a generation runs and the prompt
// value to bind, or the issues with its parameters.
//
// buildGeneration 合成一次生成要运行的定义与要绑定的提示词取值，或返回参数中的问题。
func buildGeneration(req studioGenerationRequest, form *studioRunForm) (flowdef.Definition, string, []flowdef.Issue) {
	def := flowdef.Definition{
		Inputs:  []flowdef.Input{{Name: genPrompt, Label: "提示词", Type: flowdef.TypeText, Required: true}},
		Nodes:   []flowdef.Node{{ID: genInputNode, Type: flowdef.NodeInput, Position: flowdef.Position{X: 0, Y: 0}}},
		Edges:   []flowdef.Edge{},
		Outputs: []flowdef.Output{},
	}
	ref := func(scope, field string) string { return "{{" + scope + "." + field + "}}" }
	promptRef := ref(flowdef.InputsScope, genPrompt)
	var prompt string
	switch req.Kind {
	case studioGenerationImage:
		var p studioImageParams
		if err := decodeParams(req.Params, &p); err != nil {
			return def, "", []flowdef.Issue{genIssue("", string(flowdef.CodeInvalidJSON), "the parameters are not valid for an image generation")}
		}
		if p.Count == 0 {
			p.Count = 1
		}
		if p.Count < 1 || p.Count > maxStudioImageCount {
			return def, "", []flowdef.Issue{genIssue("count", string(flowdef.CodeInvalidValue), fmt.Sprintf("count must be 1 to %d", maxStudioImageCount))}
		}
		prompt = p.Prompt
		image := flowdef.ImageConfig{Model: strings.TrimSpace(p.Model), Prompt: promptRef, Size: strings.TrimSpace(p.Size)}
		// Every image node takes the same reference images.
		// 每个图像节点都使用同一组参考图。
		_, _, refs := generationImages(req, form)
		if o := p.Studio; o != nil {
			mask := form.file("mask") != nil || req.Inputs["mask"] != nil && strings.TrimSpace(string(req.Inputs["mask"])) != "null"
			if image.Model == "" || image.Size != "" || p.Count != 1 || !o.Valid(prompt, len(refs), mask) {
				return def, "", []flowdef.Issue{genIssue("studio", string(flowdef.CodeInvalidValue), "invalid image editing options")}
			}
			if mask {
				refs = append(refs, "mask")
			}
			def.Inputs[0].Required = o.Mode != "upscale" && o.Mode != "svg"
		}
		for _, name := range refs {
			def.Inputs = append(def.Inputs, flowdef.Input{Name: name, Type: flowdef.TypeImage, Required: p.Studio != nil})
			image.ReferenceImages = append(image.ReferenceImages, ref(flowdef.InputsScope, name))
		}
		cfg, _ := json.Marshal(image)
		for i := 1; i <= p.Count; i++ {
			id := "image_" + strconv.Itoa(i)
			def.Nodes = append(def.Nodes, flowdef.Node{ID: id, Type: flowdef.NodeImage, Config: cfg, Position: flowdef.Position{X: 300, Y: float64(i-1) * 140}})
			def.Edges = append(def.Edges, flowdef.Edge{From: genInputNode, To: id}, flowdef.Edge{From: id, To: genOutputNode})
			def.Outputs = append(def.Outputs, flowdef.Output{Name: id, Ref: ref(id, flowdef.FieldImage)})
		}
	case studioGenerationVideo:
		var p studioVideoParams
		if err := decodeParams(req.Params, &p); err != nil {
			return def, "", []flowdef.Issue{genIssue("", string(flowdef.CodeInvalidJSON), "the parameters are not valid for a video generation")}
		}
		prompt = p.Prompt
		cfg := flowdef.VideoConfig{
			Model: strings.TrimSpace(p.Model), Prompt: promptRef, Resolution: p.Resolution, Ratio: p.Ratio, Duration: p.Duration,
			GenerateAudio: p.GenerateAudio, Watermark: p.Watermark, OutputFormat: p.OutputFormat,
			ReferenceImageURLs: p.ReferenceImageURLs, ReferenceVideoURLs: p.ReferenceVideoURLs, ReferenceAudioURLs: p.ReferenceAudioURLs,
		}
		first, last, refs := generationImages(req, form)
		image := func(name string) string {
			def.Inputs = append(def.Inputs, flowdef.Input{Name: name, Type: flowdef.TypeImage})
			return ref(flowdef.InputsScope, name)
		}
		if first {
			cfg.FirstFrame = image(genFirstFrame)
		}
		if last {
			cfg.LastFrame = image(genLastFrame)
		}
		for _, name := range refs {
			cfg.ReferenceImages = append(cfg.ReferenceImages, image(name))
		}
		raw, _ := json.Marshal(cfg)
		def.Nodes = append(def.Nodes, flowdef.Node{ID: genVideoNode, Type: flowdef.NodeVideo, Config: raw, Position: flowdef.Position{X: 300, Y: 0}})
		def.Edges = append(def.Edges, flowdef.Edge{From: genInputNode, To: genVideoNode}, flowdef.Edge{From: genVideoNode, To: genOutputNode})
		def.Outputs = append(def.Outputs,
			flowdef.Output{Name: flowdef.FieldVideo, Ref: ref(genVideoNode, flowdef.FieldVideo)},
			flowdef.Output{Name: flowdef.FieldLastFrame, Ref: ref(genVideoNode, flowdef.FieldLastFrame)})
	default:
		return def, "", []flowdef.Issue{{Field: "kind", Code: flowdef.CodeInvalidValue, Message: `kind must be "image" or "video"`}}
	}
	if def.Inputs[0].Required && strings.TrimSpace(prompt) == "" {
		return def, "", []flowdef.Issue{genIssue("prompt", string(flowdef.CodeRequired), "a prompt is required")}
	}
	def.Nodes = append(def.Nodes, flowdef.Node{ID: genOutputNode, Type: flowdef.NodeOutput, Position: flowdef.Position{X: 600, Y: 0}})
	if err := flowdef.Validate(def); err != nil {
		var invalid *flowdef.ValidationError
		if errors.As(err, &invalid) {
			return def, "", generationIssues(def, invalid.Issues)
		}
		return def, "", []flowdef.Issue{genIssue("", string(flowdef.CodeInvalidValue), "the parameters are not valid")}
	}
	return def, prompt, nil
}

// generationIssues relocates the issues of a built definition onto what the
// caller sent: a generation node's config field becomes params.<field>, and
// an image slot the input it came from.
//
// generationIssues 把合成定义的问题重新定位到调用方发送的内容上：生成节点的 config 字段
// 变为 params.<字段>，图片槽位变为它来自的输入。
func generationIssues(def flowdef.Definition, issues []flowdef.Issue) []flowdef.Issue {
	var video flowdef.VideoConfig
	var refs []string
	for _, n := range def.Nodes {
		switch n.Type {
		case flowdef.NodeVideo:
			video, _ = n.Video()
			refs = video.ReferenceImages
		case flowdef.NodeImage:
			// Every image node of a generation has the same config.
			// 一次生成的每个图像节点配置都相同。
			if image, err := n.Image(); err == nil {
				refs = image.ReferenceImages
			}
		}
	}
	slot := func(value string) string {
		return strings.TrimSuffix(strings.TrimPrefix(value, "{{"+flowdef.InputsScope+"."), "}}")
	}
	out := make([]flowdef.Issue, 0, len(issues))
	seen := map[string]bool{}
	for _, is := range issues {
		field, ok := strings.CutPrefix(is.Field, "config.")
		switch {
		case !ok:
		case field == "first_frame" && video.FirstFrame == "":
			// A model that needs one was given none.
			// 模型需要首帧而没有提供。
			is.Field = "inputs." + genFirstFrame
		case field == "first_frame":
			is.Field = "inputs." + slot(video.FirstFrame)
		case field == "last_frame":
			is.Field = "inputs." + slot(video.LastFrame)
		case strings.HasPrefix(field, "reference_images["):
			i, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(field, "reference_images["), "]"))
			if i >= 0 && i < len(refs) {
				is.Field = "inputs." + slot(refs[i])
			} else {
				is.Field = "params.reference_images"
			}
		default:
			// A link's issue goes on its list: params.reference_video_urls.
			// 链接的问题定位到其列表：params.reference_video_urls。
			if i := strings.IndexByte(field, '['); i >= 0 {
				field = field[:i]
			}
			is.Field = "params." + field
		}
		is.Node = ""
		key := is.Field + "\x00" + string(is.Code)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, is)
	}
	return out
}

// startGeneration implements POST /studio/v1/generations. The answer is 202
// with the run, like starting a flow run; problems with the parameters are
// 400 invalid_params with issues on params.<field>, problems with the images
// 400 invalid_inputs with issues on inputs.<name>.
//
// startGeneration 实现 POST /studio/v1/generations。应答与启动编排运行一样，是 202 并附上
// 运行；参数有误时为 400 invalid_params，问题定位到 params.<字段>；图片有误时为 400
// invalid_inputs，问题定位到 inputs.<名称>。
func (s *studioFlows) startGeneration(w http.ResponseWriter, r *http.Request) {
	var req studioGenerationRequest
	form, ok := parseStudioUpload(w, r, &req)
	if !ok {
		return
	}
	defer form.close()
	def, prompt, issues := buildGeneration(req, form)
	if len(issues) > 0 {
		writeStudioIssues(w, "invalid_params", "the generation parameters are not valid", issues, false)
		return
	}
	if issues := s.unavailableModels(r.Context(), def); len(issues) > 0 {
		code := codeModelUnavailable
		if issues[0].Code == codeImagesUnavailable || issues[0].Code == codeVideoUnavailable || issues[0].Code == codeImageReferenceUnsupported {
			code = string(issues[0].Code)
		} else if issues[0].Code == codeInvalidInput {
			// The model is there; it cannot take these settings.
			// 模型可用，只是不接受这些设置。
			code = "invalid_params"
		}
		writeStudioIssues(w, code, "the generation cannot run with what is available now", generationIssues(def, issues), false)
		return
	}
	var image studioImageParams
	if req.Kind == studioGenerationImage {
		_ = decodeParams(req.Params, &image) // validated by buildGeneration
		if image.Studio != nil {
			candidates := s.h.sched.StudioImageCandidates(r.Context(), strings.TrimSpace(image.Model))
			if len(candidates) == 0 {
				writeStudioError(w, 400, codeModelUnavailable, "advanced image editing unavailable")
				return
			}
			if !studioOptionsAllowed(candidates, *image.Studio) {
				writeStudioError(w, 400, "invalid_params", "unsupported editing options for this image model")
				return
			}
		}
	}
	draft, err := json.Marshal(def)
	if err != nil {
		writeStudioError(w, http.StatusInternalServerError, "internal", "the generation could not be prepared")
		return
	}
	inputs := make(map[string]json.RawMessage, len(req.Inputs)+1)
	for name, raw := range req.Inputs {
		inputs[name] = raw
	}
	inputs[genPrompt], _ = json.Marshal(prompt)
	owner := studioOwnerOf(r)
	runID := studioRunIDPrefix + idgen.New()
	staged, ok := s.stageInputFiles(w, r, owner, runID, def, studioRunRequest{Inputs: inputs}, form)
	if !ok {
		return
	}
	spec := studioRunSpec{studio: image.Studio, id: runID, kind: req.Kind, def: def, draft: draft, inputs: staged.values, files: staged.files}
	run, err := s.runner.start(r.Context(), owner, spec)
	if err != nil {
		s.discard(r.Context(), staged)
		var invalid *flowdef.ValidationError
		var lacking *flow.SeedError
		if errors.As(err, &lacking) {
			writeSeedError(w, lacking)
			return
		}
		if errors.As(err, &invalid) {
			writeStudioIssues(w, "invalid_inputs", "the input values are not valid", invalid.Issues, invalid.Truncated)
			return
		}
		s.storeError(w, err)
		return
	}
	writeStudioJSON(w, http.StatusAccepted, renderRun(run))
}

// generations implements GET /studio/v1/generations?kind=&cursor=&limit=,
// the member's generation runs of one kind, newest first.
//
// generations 实现 GET /studio/v1/generations?kind=&cursor=&limit=：该成员某一种类的生成
// 运行，最新的在前。
func (s *studioFlows) generations(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if kind != studioGenerationImage && kind != studioGenerationVideo {
		writeStudioError(w, http.StatusBadRequest, "invalid_request", `kind must be "image" or "video"`)
		return
	}
	cursor, limit, ok := pageParams(w, r)
	if !ok {
		return
	}
	page, err := s.store.ListGenerations(r.Context(), studioOwnerOf(r), kind, cursor, limit)
	if err != nil {
		s.storeError(w, err)
		return
	}
	out := struct {
		Data []studioRunJSON `json:"data"`
		Next string          `json:"next,omitempty"`
	}{Data: make([]studioRunJSON, len(page.Runs)), Next: page.Next}
	for i, run := range page.Runs {
		out.Data[i] = renderRun(run)
	}
	writeStudioJSON(w, http.StatusOK, out)
}
