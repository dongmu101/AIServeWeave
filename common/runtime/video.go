package runtime

import (
	"fmt"
	"slices"
	"strings"

	"AIServeWeave/common/pricing"
)

// CapabilityVideoGeneration marks a video model. Its runtime serves it
// through WorkflowRuntime: Submit takes a VideoRequest as the template,
// Status reports the run and, once it succeeded, the billed usage, and
// OpenArtifact(VideoArtifact(run)) streams the file. It is deliberately not
// CapabilityWorkflowExecution, which would offer the runtime to ComfyUI
// workflows.
//
// CapabilityVideoGeneration 标记视频模型。其运行时通过 WorkflowRuntime 提供服务：Submit
// 以 VideoRequest 为模板，Status 报告运行状态并在成功后给出计费用量，
// OpenArtifact(VideoArtifact(run)) 流式返回文件。它刻意不是
// CapabilityWorkflowExecution，否则该运行时会被提供给 ComfyUI 工作流。
const CapabilityVideoGeneration Capability = "video_generation"

// VideoMeter is the pricing meter of one second of video at resolution
// ("720p"), or the resolution-less root for an unknown one.
//
// VideoMeter 是 resolution（"720p"）下一秒视频的计量项；分辨率未知时为不带分辨率的根。
func VideoMeter(resolution string) string {
	name := pricing.MeterVideoSecond + "." + strings.ToLower(resolution)
	if resolution == "" || !pricing.ValidMeterName(name) {
		return pricing.MeterVideoSecond
	}
	return name
}

// VideoRequest asks for one video. Frames and reference images are data: URLs
// or https links; videos and audio are https links the provider fetches
// itself. It carries no path, header or credential.
//
// VideoRequest 请求一段视频。帧与参考图是 data: URL 或 https 链接；视频与音频是由供应商
// 自行获取的 https 链接。它不携带路径、请求头或凭据。
type VideoRequest struct {
	Model           string   `json:"model"`
	Prompt          string   `json:"prompt,omitempty"`
	FirstFrame      string   `json:"first_frame,omitempty"`
	LastFrame       string   `json:"last_frame,omitempty"`
	ReferenceImages []string `json:"reference_images,omitempty"`
	ReferenceVideos []string `json:"reference_videos,omitempty"`
	ReferenceAudios []string `json:"reference_audios,omitempty"`
	Resolution      string   `json:"resolution,omitempty"`
	Ratio           string   `json:"ratio,omitempty"`
	Duration        int      `json:"duration,omitempty"`
	Watermark       bool     `json:"watermark,omitempty"`
}

// MaxVideoPromptBytes bounds VideoRequest.Prompt.
// MaxVideoPromptBytes 限制 VideoRequest.Prompt 的字节数。
const MaxVideoPromptBytes = 32 << 10

// VideoContentRejected is the WorkflowStatus.ErrorSummary of a video the
// provider's content check refused.
//
// VideoContentRejected 是被供应商内容检查拒绝的视频所用的 WorkflowStatus.ErrorSummary。
const VideoContentRejected = "content_rejected"

// VideoArtifact names the one file of a succeeded video run.
// VideoArtifact 指明一次成功视频运行的唯一文件。
func VideoArtifact(runID string) ArtifactRef {
	return ArtifactRef{RunID: runID, Filename: "video.mp4", Type: "video"}
}

// VideoProfile is what a known video model accepts. The Agent refuses a
// request outside it before creating a paid task, and the Gateway publishes
// it so a form offers only what the model takes.
//
// VideoProfile 是一个已知视频模型接受的内容。Agent 在创建付费任务前拒绝超出范围的请求，
// Gateway 则把它公布出去，使表单只提供模型接受的选项。
type VideoProfile struct {
	// Resolutions and DefaultDuration also say what a request that names
	// neither gets: the first resolution, for that many seconds.
	// Resolutions 与 DefaultDuration 也说明未指定时的取值：第一个分辨率、该时长（秒）。
	Resolutions []string `json:"resolutions"`
	// Ratios is empty for a model whose output follows its first frame.
	// Ratios 为空表示输出比例跟随首帧。
	Ratios          []string `json:"ratios"`
	MinDuration     int      `json:"min_duration"`
	MaxDuration     int      `json:"max_duration"`
	DefaultDuration int      `json:"default_duration"`
	// FirstFrame is "", "optional" or "required".
	// FirstFrame 为 ""、"optional" 或 "required"。
	FirstFrame string `json:"first_frame,omitempty"`
	LastFrame  bool   `json:"last_frame,omitempty"`
	// MaxReferences bounds reference images and videos together; a model
	// with references needs at least one. MaxReferenceVideoDuration is the
	// longest output once a reference video is used.
	// MaxReferences 限制参考图与参考视频的合计数量；带参考的模型至少需要一个。
	// MaxReferenceVideoDuration 是使用参考视频时的最长输出。
	MaxReferences             int `json:"max_references,omitempty"`
	MaxReferenceVideoDuration int `json:"max_reference_video_duration,omitempty"`
	MaxAudios                 int `json:"max_audios,omitempty"`
}

// Values of VideoProfile.FirstFrame. / VideoProfile.FirstFrame 的取值。
const (
	VideoInputOptional = "optional"
	VideoInputRequired = "required"
)

var (
	wanResolutions = []string{"720p", "1080p"}
	wanRatios      = []string{"16:9", "9:16", "1:1", "4:3", "3:4"}

	// wanProfiles follow Alibaba Cloud's Wan 2.7 references, last checked on
	// 2027-01-01. A dated snapshot ("wan2.7-t2v-2026-06-12") shares its
	// family's profile.
	// wanProfiles 依据阿里云 Wan 2.7 的接口文档，最近一次核对为 2027-01-01。带日期的快照
	// （"wan2.7-t2v-2026-06-12"）沿用其系列的参数。
	wanProfiles = []struct {
		family  string
		profile VideoProfile
	}{
		{"wan2.7-t2v", VideoProfile{Resolutions: wanResolutions, Ratios: wanRatios, MinDuration: 2, MaxDuration: 15, DefaultDuration: 5, MaxAudios: 1}},
		{"wan2.7-i2v", VideoProfile{Resolutions: wanResolutions, MinDuration: 2, MaxDuration: 15, DefaultDuration: 5, FirstFrame: VideoInputRequired, LastFrame: true, MaxAudios: 1}},
		{"wan2.7-r2v", VideoProfile{Resolutions: wanResolutions, Ratios: wanRatios, MinDuration: 2, MaxDuration: 15, DefaultDuration: 5, FirstFrame: VideoInputOptional, MaxReferences: 5, MaxReferenceVideoDuration: 10}},
	}
)

// VideoModelProfile returns what model accepts, and false for a model that is
// not a known video model.
//
// VideoModelProfile 返回 model 接受的内容；model 不是已知视频模型时返回 false。
func VideoModelProfile(model string) (VideoProfile, bool) {
	for _, known := range wanProfiles {
		if modelFamily(model, known.family) {
			return known.profile, true
		}
	}
	return VideoProfile{}, false
}

// modelFamily reports whether id is family itself or a dated or qualified
// variant of it ("family-...").
//
// modelFamily 报告 id 是否为 family 本身，或其带日期、带限定的变体（"family-..."）。
func modelFamily(id, family string) bool {
	return id == family || strings.HasPrefix(id, family+"-")
}

// VideoParamError says which field of a VideoRequest a model cannot take.
// Message names fields and allowed values only, never the request's content.
//
// VideoParamError 说明 VideoRequest 的哪个字段是模型不接受的。Message 只指出字段与允许的
// 取值，从不包含请求内容。
type VideoParamError struct {
	// Field is the field's JSON name. / Field 是该字段的 JSON 名称。
	Field   string
	Message string
}

func (e *VideoParamError) Error() string { return e.Message }

// Check returns why req cannot be served under p as a *VideoParamError, or
// nil.
//
// Check 以 *VideoParamError 返回 req 为何不能按 p 提供服务，可以时返回 nil。
func (p VideoProfile) Check(req VideoRequest) error {
	refuse := func(field, format string, args ...any) error {
		return &VideoParamError{Field: field, Message: fmt.Sprintf(format, args...)}
	}
	references := len(req.ReferenceImages) + len(req.ReferenceVideos)
	maxDuration := p.MaxDuration
	if len(req.ReferenceVideos) > 0 && p.MaxReferenceVideoDuration > 0 {
		maxDuration = p.MaxReferenceVideoDuration
	}
	switch {
	case len(req.Prompt) > MaxVideoPromptBytes:
		return refuse("prompt", "prompt is longer than %d bytes", MaxVideoPromptBytes)
	case strings.TrimSpace(req.Prompt) == "" && p.FirstFrame != VideoInputRequired:
		return refuse("prompt", "prompt is required")
	case req.Resolution != "" && !slices.Contains(p.Resolutions, req.Resolution):
		return refuse("resolution", "resolution must be one of %s", strings.Join(p.Resolutions, ", "))
	case req.Ratio != "" && len(p.Ratios) == 0:
		return refuse("ratio", "ratio is not accepted: the video follows its first frame")
	case req.Ratio != "" && !slices.Contains(p.Ratios, req.Ratio):
		return refuse("ratio", "ratio must be one of %s", strings.Join(p.Ratios, ", "))
	case req.Duration != 0 && (req.Duration < p.MinDuration || req.Duration > maxDuration):
		return refuse("duration", "duration must be between %d and %d seconds", p.MinDuration, maxDuration)
	case req.FirstFrame == "" && p.FirstFrame == VideoInputRequired:
		return refuse("first_frame", "first_frame is required")
	case req.FirstFrame != "" && p.FirstFrame == "":
		return refuse("first_frame", "first_frame is not accepted")
	case req.LastFrame != "" && !p.LastFrame:
		return refuse("last_frame", "last_frame is not accepted")
	case references > p.MaxReferences:
		if p.MaxReferences == 0 {
			return refuse("reference_images", "reference images and videos are not accepted")
		}
		return refuse("reference_images", "at most %d reference images and videos are accepted", p.MaxReferences)
	case p.MaxReferences > 0 && references == 0:
		return refuse("reference_images", "at least one reference image or video is required")
	case len(req.ReferenceAudios) > p.MaxAudios:
		return refuse("reference_audios", "at most %d audio link(s) are accepted", p.MaxAudios)
	}
	return nil
}
