package qwen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"AIServeWeave/common/mediafetch"
	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
)

// Video generation is a task at the provider: create it, ask after it, fetch
// the file. Those are WorkflowRuntime's operations, so the existing tunnel
// carries them unchanged and a run survives an Agent restart: its id is the
// provider's task id, and nothing about it is kept here.
//
// 视频生成在供应商侧是一个任务：创建、询问、取回文件。这正是 WorkflowRuntime 的操作，
// 因此现有隧道无需改动即可承载；运行也不受 Agent 重启影响：其 id 就是供应商的任务 id，
// 本地不保存任何状态。

var taskIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,128}$`)

type videoMedia struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type videoBody struct {
	Model string `json:"model"`
	Input struct {
		Prompt   string       `json:"prompt,omitempty"`
		AudioURL string       `json:"audio_url,omitempty"`
		Media    []videoMedia `json:"media,omitempty"`
	} `json:"input"`
	Parameters struct {
		Resolution string `json:"resolution,omitempty"`
		Ratio      string `json:"ratio,omitempty"`
		Duration   int    `json:"duration,omitempty"`
		Watermark  bool   `json:"watermark"`
		// Audio is left out unless turned off: on is the default of the
		// models that have the setting, and the others refuse it.
		// Audio 只在关闭时发送：有这项设置的模型默认开启，其他模型不接受它。
		Audio *bool `json:"audio,omitempty"`
	} `json:"parameters"`
}

func newVideoBody(req runtime.VideoRequest, profile runtime.VideoProfile) videoBody {
	var body videoBody
	body.Model = req.Model
	body.Input.Prompt = req.Prompt
	add := func(kind string, urls ...string) {
		for _, u := range urls {
			if u != "" {
				body.Input.Media = append(body.Input.Media, videoMedia{Type: kind, URL: u})
			}
		}
	}
	// References come first and in order: the prompt refers to them by
	// position ("image 1", "video 2").
	// 参考素材在前且保持顺序：提示词按位置引用它们（"图1"、"视频2"）。
	add("reference_image", req.ReferenceImages...)
	add("reference_video", req.ReferenceVideos...)
	add("first_frame", req.FirstFrame)
	add("last_frame", req.LastFrame)
	if len(req.ReferenceAudios) > 0 {
		switch {
		case profile.MaxReferences > 0:
			add("reference_audio", req.ReferenceAudios...)
		case profile.FirstFrame == runtime.VideoInputRequired:
			add("driving_audio", req.ReferenceAudios[0])
		default:
			body.Input.AudioURL = req.ReferenceAudios[0]
		}
	}
	body.Parameters.Resolution = strings.ToUpper(req.Resolution)
	body.Parameters.Ratio = req.Ratio
	body.Parameters.Duration = req.Duration
	body.Parameters.Watermark = req.Watermark
	if req.Silent {
		body.Parameters.Audio = new(bool)
	}
	return body
}

// task is the provider's task document.
// task 是供应商的任务文档。
type task struct {
	Output struct {
		ID       string `json:"task_id"`
		Status   string `json:"task_status"`
		VideoURL string `json:"video_url"`
		Code     string `json:"code"`
	} `json:"output"`
	Usage struct {
		Duration float64 `json:"duration"`
		// Resolution is documented as a number; a string is tolerated, since
		// failing to read a finished task would lose a paid video.
		// Resolution 的文档类型是数字；也容忍字符串，因为读不出已完成的任务就会丢掉一段
		// 已付费的视频。
		Resolution json.RawMessage `json:"SR"`
	} `json:"usage"`
}

// Submit creates a video task from a runtime.VideoRequest in req.Template.
// It is never retried: a repeated creation is a second paid video.
//
// Submit 用 req.Template 中的 runtime.VideoRequest 创建视频任务。它从不重试：重复创建就是
// 第二段付费视频。
func (r *Runtime) Submit(ctx context.Context, req runtime.WorkflowRequest) (runtime.WorkflowRun, error) {
	const op = "video_submit"
	var video runtime.VideoRequest
	dec := json.NewDecoder(bytes.NewReader(req.Template))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&video); err != nil {
		return runtime.WorkflowRun{}, r.base.Errorf(runtime.ErrorInvalidConfig, op, "the video request is not valid")
	}
	profile, known := runtime.VideoModelProfile(strings.ToLower(video.Model))
	if !known {
		return runtime.WorkflowRun{}, r.base.Errorf(runtime.ErrorCapability, op, "this runtime generates videos only, and the model is not a video model")
	}
	if err := profile.Check(video); err != nil {
		return runtime.WorkflowRun{}, r.base.Errorf(runtime.ErrorInvalidConfig, op, "%v", err)
	}
	release, err := r.base.BeginRequest(op, video.Model, runtime.CapabilityVideoGeneration)
	if err != nil {
		return runtime.WorkflowRun{}, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()
	var created task
	if err := r.native(ctx, op, http.MethodPost, videoPath, true, newVideoBody(video, profile), &created); err != nil {
		return runtime.WorkflowRun{}, mediaFailure(err)
	}
	if !taskIDPattern.MatchString(created.Output.ID) {
		return runtime.WorkflowRun{}, r.base.Errorf(runtime.ErrorProtocol, op, "the provider returned no task id")
	}
	return runtime.WorkflowRun{ID: created.Output.ID, RuntimeID: r.cfg.ID, SubmittedAt: r.base.Clock().Now()}, nil
}

func (r *Runtime) task(ctx context.Context, operation, runID string) (task, error) {
	var t task
	if err := r.base.CheckOpen(operation); err != nil {
		return t, err
	}
	if !taskIDPattern.MatchString(runID) {
		return t, r.base.Errorf(runtime.ErrorInvalidConfig, operation, "the run id is not a task id")
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.ProbeTimeout)
	defer cancel()
	if err := r.native(ctx, operation, http.MethodGet, tasksPath+runID, false, nil, &t); err != nil {
		return t, mediaFailure(err)
	}
	return t, nil
}

// Status asks after one task. A failed task's summary is
// runtime.VideoContentRejected or the provider's error code, which follows
// runtime.VideoInputRejected when the request is at fault; never its text.
//
// Status 询问一个任务。失败任务的摘要为 runtime.VideoContentRejected 或供应商的错误码，
// 问题出在请求时错误码前带 runtime.VideoInputRejected；从不是其文本。
func (r *Runtime) Status(ctx context.Context, runID string) (runtime.WorkflowStatus, error) {
	const op = "video_status"
	t, err := r.task(ctx, op, runID)
	if err != nil {
		return runtime.WorkflowStatus{}, err
	}
	switch t.Output.Status {
	case "PENDING":
		return runtime.WorkflowStatus{State: runtime.WorkflowPending}, nil
	case "RUNNING":
		return runtime.WorkflowStatus{State: runtime.WorkflowRunning}, nil
	case "SUCCEEDED":
		return runtime.WorkflowStatus{State: runtime.WorkflowSucceeded, Usage: videoUsage(t)}, nil
	case "CANCELED", "CANCELLED":
		return runtime.WorkflowStatus{State: runtime.WorkflowCancelled}, nil
	case "FAILED":
		summary := providerCode(t.Output.Code).Error()
		switch {
		case contentRejected(t.Output.Code):
			summary = runtime.VideoContentRejected
		case strings.HasPrefix(t.Output.Code, "InvalidParameter"), strings.HasPrefix(t.Output.Code, "InvalidURL"):
			summary = runtime.VideoInputRejected + ": " + summary
		}
		return runtime.WorkflowStatus{State: runtime.WorkflowFailed, ErrorSummary: summary}, nil
	case "UNKNOWN":
		// The provider keeps a task for 24 hours.
		// 供应商保留任务 24 小时。
		return runtime.WorkflowStatus{State: runtime.WorkflowFailed, ErrorSummary: "task_unknown"}, nil
	}
	return runtime.WorkflowStatus{}, r.base.Errorf(runtime.ErrorProtocol, op, "the provider returned an unknown task status")
}

// videoUsage is the billed seconds at the billed resolution. They count the
// reference video too when there is one, as the provider's bill does. Nil
// when the provider reported none.
//
// videoUsage 是按计费分辨率的计费秒数。有参考视频时也计入其时长，与供应商账单一致。供应商
// 没有上报时为 nil。
func videoUsage(t task) *runtime.Usage {
	seconds := math.Ceil(t.Usage.Duration)
	if !(seconds > 0) || seconds > 24*3600 {
		return nil
	}
	resolution := strings.TrimRight(strings.Trim(string(t.Usage.Resolution), `"`), "Pp")
	if n, err := strconv.Atoi(resolution); err != nil || n <= 0 {
		resolution = ""
	} else {
		resolution += "p"
	}
	// The total is reported beside its resolution, as input is beside its
	// cached part, so the two never look inconsistent to the control plane.
	// 总秒数与按分辨率的秒数一并上报，如同输入总数与其缓存部分，使控制面不会认为二者不一致。
	usage := &runtime.Usage{Details: map[string]int64{pricing.MeterVideoSecond: int64(seconds)}}
	if meter := runtime.VideoMeter(resolution); meter != pricing.MeterVideoSecond {
		usage.AddDetail(meter, int64(seconds))
	}
	return usage
}

// Cancel stops a task that is still queued. The provider refuses once it
// runs, which is reported as ErrorCancelUnsupported.
//
// Cancel 停止仍在排队的任务。任务一旦开始执行供应商就会拒绝，此时以
// ErrorCancelUnsupported 上报。
func (r *Runtime) Cancel(ctx context.Context, runID string) error {
	const op = "video_cancel"
	if err := r.base.CheckOpen(op); err != nil {
		return err
	}
	if !taskIDPattern.MatchString(runID) {
		return r.base.Errorf(runtime.ErrorInvalidConfig, op, "the run id is not a task id")
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.ProbeTimeout)
	defer cancel()
	err := r.native(ctx, op, http.MethodPost, tasksPath+runID+"/cancel", false, nil, nil)
	var rerr *runtime.RuntimeError
	if errors.As(err, &rerr) && rerr.Code == runtime.ErrorProtocol && rerr.StatusCode >= 400 {
		return &runtime.RuntimeError{Code: runtime.ErrorCancelUnsupported, RuntimeID: r.cfg.ID, Kind: runtime.KindQwen, Operation: op,
			StatusCode: rerr.StatusCode, Message: "the task is no longer queued and cannot be cancelled", Cause: runtime.ErrCancelUnsupported}
	}
	return mediaFailure(err)
}

// Artifacts names the finished video, or nothing while there is none.
// Artifacts 指明已完成的视频；尚无视频时为空。
func (r *Runtime) Artifacts(ctx context.Context, runID string) ([]runtime.ArtifactRef, error) {
	t, err := r.task(ctx, "video_artifacts", runID)
	if err != nil || t.Output.VideoURL == "" {
		return nil, err
	}
	return []runtime.ArtifactRef{runtime.VideoArtifact(runID)}, nil
}

// OpenArtifact streams the finished video from the provider's temporary
// link, which is asked for again each time and never leaves this process.
//
// OpenArtifact 从供应商的临时链接流式读取已完成的视频。该链接每次重新询问，从不离开本进程。
func (r *Runtime) OpenArtifact(ctx context.Context, ref runtime.ArtifactRef) (runtime.Artifact, error) {
	const op = "video_open"
	if ref != runtime.VideoArtifact(ref.RunID) {
		return runtime.Artifact{}, r.base.Errorf(runtime.ErrorInvalidConfig, op, "a video run has only its video")
	}
	t, err := r.task(ctx, op, ref.RunID)
	if err != nil {
		return runtime.Artifact{}, err
	}
	if t.Output.VideoURL == "" {
		return runtime.Artifact{}, r.base.Errorf(runtime.ErrorUpstream, op, "the task has no video")
	}
	body, size, contentType, err := mediafetch.Open(ctx, r.download, t.Output.VideoURL, 0)
	if err != nil {
		return runtime.Artifact{}, r.downloadFailure(ctx, op, err)
	}
	return runtime.Artifact{Ref: ref, ContentType: contentType, Size: size, Body: body}, nil
}

// Subscribe is not offered: the provider has no event stream for a task, and
// Status answers the same question.
//
// Subscribe 不提供：供应商没有任务事件流，Status 回答的是同一个问题。
func (r *Runtime) Subscribe(context.Context, string) (runtime.Stream[runtime.WorkflowEvent], error) {
	return nil, r.unsupported("video_subscribe")
}

// UploadInput is not offered: a video request carries its images inline.
// UploadInput 不提供：视频请求内联携带图片。
func (r *Runtime) UploadInput(context.Context, runtime.InputUploadMeta, io.Reader) (runtime.InputUploadResult, error) {
	return runtime.InputUploadResult{}, r.unsupported("video_input")
}

func (r *Runtime) unsupported(operation string) error {
	return &runtime.RuntimeError{Code: runtime.ErrorCapability, RuntimeID: r.cfg.ID, Kind: runtime.KindQwen, Operation: operation,
		Message: "this operation is not available for hosted video generation", Cause: runtime.ErrCapabilityUnsupported}
}
