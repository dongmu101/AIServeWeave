package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"AIServeWeave/common/flowdef"
	"AIServeWeave/common/nodeaccess"
	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/flow"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// A video model a node publishes (runtime.CapabilityVideoGeneration, today
// Alibaba's Wan and HappyWan models) is run on that node instead of on
// Volcengine Ark, so the provider key never leaves the node. The run stays on
// the node that created the task: a second creation would be a second paid
// video. What the node's provider billed is ledgered under that node, which
// is how the control plane leaves a tenant's own key uncharged.
//
// 由节点发布的视频模型（runtime.CapabilityVideoGeneration，目前是阿里云的万相与 HappyWan
// 模型）在该节点上运行，而不走火山方舟，因此供应商 Key 从不离开节点。一次运行固定在创建
// 任务的节点上：再创建一次就是第二段付费视频。节点的供应商所计的费用记在该节点名下，控制面
// 据此不对租户自己的 Key 扣费。

const (
	// nodeVideoPollInterval is how often a node is asked after a video, and
	// nodeVideoPollFailures how many failed asks in a row give up: five
	// minutes, long enough for an Agent to restart without losing a paid
	// video.
	// nodeVideoPollInterval 是向节点询问视频的间隔；nodeVideoPollFailures 是连续多少次
	// 询问失败后放弃：合五分钟，足够 Agent 重启而不丢失已付费的视频。
	nodeVideoPollInterval = 15 * time.Second
	nodeVideoPollFailures = 20
	// nodeVideoCopyAttempts is how often copying a finished video is tried;
	// the provider keeps it for a day.
	// nodeVideoCopyAttempts 是复制已完成视频的尝试次数；供应商会保留它一天。
	nodeVideoCopyAttempts = 3
	// nodeVideoInputLimit bounds the images of one request, before base64:
	// the Agent takes a request body of 64 MiB.
	// nodeVideoInputLimit 限制一次请求的图片总量（base64 之前）：Agent 接受的请求体为
	// 64 MiB。
	nodeVideoInputLimit = 40 << 20
)

// nodeVideoProfile is what the model the candidates serve accepts, false
// when this Gateway does not know it.
//
// nodeVideoProfile 是候选所提供的模型接受的内容；本 Gateway 不认识该模型时为 false。
func nodeVideoProfile(candidates []scheduler.Candidate) (runtime.VideoProfile, bool) {
	if len(candidates) == 0 {
		return runtime.VideoProfile{}, false
	}
	return runtime.VideoModelProfile(strings.ToLower(candidates[0].Model))
}

// videoCallFields names the setting of a call behind a runtime.VideoRequest
// field that is called differently there.
//
// videoCallFields 给出名称不同的 runtime.VideoRequest 字段所对应的调用设置。
var videoCallFields = map[string]string{
	"reference_videos": "reference_video_urls", "reference_audios": "reference_audio_urls", "silent": "generate_audio",
}

// nodeVideoRequest is call as a request a node takes, with the profile's
// defaults filled in so what runs is what the page estimated. The images are
// left as call names them. The error is a *runtime.VideoParamError for a
// setting the model cannot honour.
//
// nodeVideoRequest 把 call 转为节点接受的请求，并填入 profile 的默认值，使实际运行的与
// 页面估价的一致。图片保持 call 中的写法。模型无法满足某个设置时返回
// *runtime.VideoParamError。
func nodeVideoRequest(call flow.VideoCall, profile runtime.VideoProfile) (runtime.VideoRequest, error) {
	req := runtime.VideoRequest{
		Model: call.Model, Prompt: call.Prompt, FirstFrame: call.FirstFrame, LastFrame: call.LastFrame,
		ReferenceImages: slices.Concat(call.ReferenceImages, call.ReferenceImageURLs),
		ReferenceVideos: call.ReferenceVideoURLs, ReferenceAudios: call.ReferenceAudioURLs,
		Resolution: call.Resolution, Ratio: call.Ratio, Duration: call.Duration,
		Watermark: call.Watermark != nil && *call.Watermark, Silent: call.GenerateAudio != nil && !*call.GenerateAudio,
	}
	if req.Resolution == "" {
		req.Resolution = profile.Resolutions[0]
	}
	if req.Duration == 0 {
		req.Duration = profile.DefaultDuration
	}
	if req.Ratio == "adaptive" && len(profile.Ratios) == 0 {
		// Following the first frame is what these models always do.
		// 跟随首帧正是这类模型一贯的行为。
		req.Ratio = ""
	}
	if call.OutputFormat != "" && call.OutputFormat != "mp4" {
		return req, &runtime.VideoParamError{Field: "output_format", Message: "this model outputs mp4 only"}
	}
	for field, links := range map[string][]string{
		"reference_image_urls": call.ReferenceImageURLs, "reference_video_urls": call.ReferenceVideoURLs, "reference_audio_urls": call.ReferenceAudioURLs,
	} {
		for _, link := range links {
			if !strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "http://") {
				return req, &runtime.VideoParamError{Field: field, Message: "this model takes http(s) links only"}
			}
		}
	}
	if err := profile.Check(req); err != nil {
		var param *runtime.VideoParamError
		if errors.As(err, &param) {
			if name, ok := videoCallFields[param.Field]; ok {
				param.Field = name
			}
		}
		return req, err
	}
	return req, nil
}

// configuredVideoCall is a video node's config as the call it will make, its
// templates not yet rendered: enough to tell which settings and images it
// uses.
//
// configuredVideoCall 是视频节点的配置将发起的调用，其中的模板尚未渲染：足以判断它使用了
// 哪些设置与图片。
func configuredVideoCall(c flowdef.VideoConfig) flow.VideoCall {
	return flow.VideoCall{
		Model: c.Model, Prompt: c.Prompt, FirstFrame: c.FirstFrame, LastFrame: c.LastFrame, ReferenceImages: c.ReferenceImages,
		ReferenceImageURLs: c.ReferenceImageURLs, ReferenceVideoURLs: c.ReferenceVideoURLs, ReferenceAudioURLs: c.ReferenceAudioURLs,
		Resolution: c.Resolution, Ratio: c.Ratio, Duration: c.Duration, GenerateAudio: c.GenerateAudio, Watermark: c.Watermark,
		OutputFormat: c.OutputFormat,
	}
}

// nodeVideo generates call on one of candidates.
// nodeVideo 在 candidates 之一上生成 call。
func (d studioFlowDispatcher) nodeVideo(ctx context.Context, call flow.VideoCall, candidates []scheduler.Candidate) (flow.MediaReply, error) {
	identity, _ := IdentityFrom(ctx)
	log := d.h.logger.With(slog.String("run_id", d.session), slog.String("model", call.Model))
	profile, ok := nodeVideoProfile(candidates)
	if !ok {
		return flow.MediaReply{}, &flow.Error{Code: codeModelUnavailable}
	}
	req, err := nodeVideoRequest(call, profile)
	if err != nil {
		log.Info("a studio video request does not fit its model", slog.Any("error", err))
		return flow.MediaReply{}, &flow.Error{Code: codeInvalidInput}
	}
	// The result has to be kept somewhere before anything is paid for.
	// 在为任何东西付费之前，先确认结果有地方存放。
	target, err := d.h.files.writer(ctx, identity.TenantID)
	if err != nil || target.backend == nil {
		return flow.MediaReply{}, &flow.Error{Code: codeArtifactStorage}
	}
	left := int64(nodeVideoInputLimit)
	inline := func(id *string) error {
		if *id == "" {
			return nil
		}
		data, err := d.readReference(ctx, identity.TenantID, *id, left)
		if err != nil {
			return err
		}
		left -= int64(len(data))
		*id, err = imageDataURL(data)
		return err
	}
	if err := errors.Join(inline(&req.FirstFrame), inline(&req.LastFrame)); err != nil {
		return flow.MediaReply{}, firstFlowError(err)
	}
	for i := range call.ReferenceImages {
		if err := inline(&req.ReferenceImages[i]); err != nil {
			return flow.MediaReply{}, err
		}
	}

	var (
		run  runtime.WorkflowRun
		node scheduler.Candidate
	)
	if qerr := d.h.withQuota(ctx, func(ctx context.Context) { run, node, err = d.submitNodeVideo(ctx, req, candidates) }); qerr != nil {
		return flow.MediaReply{}, &flow.Error{Code: codeRateLimited}
	}
	if err != nil {
		log.Warn("creating a studio video task failed", slog.String("node_id", node.NodeID), slog.Any("error", err))
		return flow.MediaReply{}, nodeVideoFailure(ctx, err)
	}
	log = log.With(slog.String("node_id", node.NodeID), slog.String("task_id", run.ID))
	status, err := d.awaitNodeVideo(ctx, log, node, run.ID)
	if err != nil {
		if ctx.Err() != nil {
			d.cancelNodeVideo(ctx, log, node, run.ID)
			return flow.MediaReply{}, ctx.Err()
		}
		return flow.MediaReply{}, err
	}
	// The provider billed the video once it succeeded, whatever happens to
	// the copy.
	// 视频成功后供应商即计费，无论复制结果如何。
	if status.Usage == nil || !countsUnits(*status.Usage) {
		log.Error("a studio video succeeded without billed seconds; it is not charged")
	} else {
		d.h.ledgerUsage(ctx, node, *status.Usage, UsageEndpointVideoGeneration, call.Model)
	}
	video, err := d.copyNodeVideo(ctx, log, target, node, run.ID)
	if err != nil {
		return flow.MediaReply{}, err
	}
	return flow.MediaReply{Artifacts: []flow.Artifact{video}}, nil
}

// firstFlowError returns the first node failure joined in err, so the caller
// sees a code rather than a joined error.
//
// firstFlowError 返回 err 中合并的第一个节点失败，使调用方得到错误码而不是合并后的错误。
func firstFlowError(err error) error {
	var fe *flow.Error
	if errors.As(err, &fe) {
		return fe
	}
	return err
}

// submitNodeVideo creates the task, moving to the next candidate only when
// it is certain the previous one's provider never took it.
//
// submitNodeVideo 创建任务；只有确定前一个候选的供应商从未接受时，才换下一个候选。
func (d studioFlowDispatcher) submitNodeVideo(ctx context.Context, req runtime.VideoRequest, candidates []scheduler.Candidate) (runtime.WorkflowRun, scheduler.Candidate, error) {
	err := error(scheduler.ErrNoCapableNode)
	var last scheduler.Candidate
	for _, last = range candidates {
		req.Model = last.Model
		template, merr := json.Marshal(req)
		if merr != nil {
			return runtime.WorkflowRun{}, last, merr
		}
		var run runtime.WorkflowRun
		if run, err = d.h.sched.SubmitWorkflowTo(ctx, last, runtime.WorkflowRequest{Template: template}); err == nil {
			return run, last, nil
		}
		if !scheduler.SubmitRetryable(err) {
			break
		}
	}
	return runtime.WorkflowRun{}, last, err
}

// awaitNodeVideo asks node after the task until it ends, and returns the
// succeeded task's status.
//
// awaitNodeVideo 持续向 node 询问任务直到它结束，返回成功任务的状态。
func (d studioFlowDispatcher) awaitNodeVideo(ctx context.Context, log *slog.Logger, node scheduler.Candidate, taskID string) (runtime.WorkflowStatus, error) {
	failures := 0
	for {
		status, err := d.h.sched.WorkflowStatus(ctx, node, taskID)
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
		switch {
		case err != nil:
			if failures++; failures >= nodeVideoPollFailures {
				log.Warn("asking after a studio video task failed", slog.Any("error", err))
				return status, &flow.Error{Code: flow.CodeUpstream}
			}
		case status.State == runtime.WorkflowSucceeded:
			return status, nil
		case status.State == runtime.WorkflowCancelled:
			return status, &flow.Error{Code: codeJobCancelled}
		case status.State == runtime.WorkflowFailed:
			log.Info("a studio video task failed", slog.String("code", status.ErrorSummary))
			switch {
			case status.ErrorSummary == runtime.VideoContentRejected:
				return status, &flow.Error{Code: codeContentRejected}
			case strings.HasPrefix(status.ErrorSummary, runtime.VideoInputRejected):
				return status, &flow.Error{Code: codeInvalidInput}
			}
			return status, &flow.Error{Code: codeVideoFailed}
		default:
			failures = 0
		}
		if err := d.pause(ctx, nodeVideoPollInterval); err != nil {
			return status, err
		}
	}
}

// pause waits for interval, or returns ctx's error.
// pause 等待 interval，或返回 ctx 的错误。
func (d studioFlowDispatcher) pause(ctx context.Context, interval time.Duration) error {
	tick, stop := d.h.clock.NewTimer(interval)
	select {
	case <-ctx.Done():
		stop()
		return ctx.Err()
	case <-tick:
		return nil
	}
}

// cancelNodeVideo withdraws a task whose node was stopped, best effort. The
// provider refuses once it runs; it then runs to the end and is not ledgered.
//
// cancelNodeVideo 尽力撤回一个节点已被停止的任务。任务开始执行后供应商会拒绝；它随后运行
// 到结束，且不记账。
func (d studioFlowDispatcher) cancelNodeVideo(ctx context.Context, log *slog.Logger, node scheduler.Candidate, taskID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), studioVideoCancelTimeout)
	defer cancel()
	err := d.h.sched.CancelWorkflow(ctx, node, taskID)
	if errors.Is(err, &runtime.RuntimeError{Code: runtime.ErrorCancelUnsupported}) {
		log.Info("a stopped studio video task was already running; the provider may still bill it")
	} else if err != nil {
		log.Warn("cancelling a studio video task failed", slog.Any("error", err))
	}
}

// copyNodeVideo copies the finished video into target. It is paid for by
// now, so a broken copy is tried again.
//
// copyNodeVideo 把已完成的视频复制进 target。此时它已经付费，因此复制中断会再试。
func (d studioFlowDispatcher) copyNodeVideo(ctx context.Context, log *slog.Logger, target fileTarget, node scheduler.Candidate, taskID string) (flow.Artifact, error) {
	for attempt := 1; ; attempt++ {
		file, err := d.h.sched.OpenArtifact(ctx, node, runtime.VideoArtifact(taskID))
		if err == nil {
			var video flow.Artifact
			video, err = d.storeVideoBody(ctx, target, file.Body, file.Size, file.ContentType, fileKindVideo)
			_ = file.Body.Close()
			if err == nil {
				return video, nil
			}
		}
		if ctx.Err() != nil {
			return flow.Artifact{}, ctx.Err()
		}
		log.Warn("copying a studio video result failed", slog.Int("attempt", attempt), slog.Any("error", err))
		if attempt == nodeVideoCopyAttempts {
			var fe *flow.Error
			if errors.As(err, &fe) {
				return flow.Artifact{}, fe
			}
			return flow.Artifact{}, &flow.Error{Code: flow.CodeUpstream}
		}
		if err := d.pause(ctx, nodeVideoPollInterval); err != nil {
			return flow.Artifact{}, err
		}
	}
}

// nodeVideoFailure maps a failed task creation to a node failure, or returns
// ctx's error when the node was stopped.
//
// nodeVideoFailure 把创建任务的失败映射为节点失败；节点被停止时返回 ctx 的错误。
func nodeVideoFailure(ctx context.Context, err error) error {
	out := dispatchFailure(ctx, err)
	var fe *flow.Error
	if !errors.As(out, &fe) || fe.Code != flow.CodeUpstream {
		return out
	}
	switch {
	case errors.Is(err, &runtime.RuntimeError{Code: runtime.ErrorUnauthorized}):
		return &flow.Error{Code: codeVideoUnavailable}
	case errors.Is(err, &runtime.RuntimeError{Code: runtime.ErrorInvalidConfig}):
		return &flow.Error{Code: codeInvalidInput}
	}
	return out
}

// ownNode reports whether ctx's tenant runs nodeID, so nothing it serves is
// charged for.
//
// ownNode 报告 nodeID 是否由 ctx 上的租户运行，由它提供的内容因此都不扣费。
func ownNode(ctx context.Context, nodeID string) bool {
	identity, _ := IdentityFrom(ctx)
	owner, owned := nodeaccess.OwnerOf(nodeID)
	return owned && owner != "" && owner == identity.TenantID
}

// unitPrice is the base-tier sale price of meter among items, or of the
// nearest meter above it that has one, as the control plane charges it.
//
// unitPrice 是 items 中计量项 meter 的基础档售价；没有时取最近一个有售价的上级计量项，
// 与控制面的扣费方式一致。
func unitPrice(items []StudioPriceItem, meter string) (int64, bool) {
	for name, more := meter, true; more; name, more = pricing.Parent(name) {
		for _, it := range items {
			if it.Meter == name && it.Variant == "" && it.AboveInputTokens == 0 {
				return it.SaleMicroPerM, true
			}
		}
	}
	return 0, false
}
