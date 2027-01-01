package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"AIServeWeave/common/arkvideo"
	"AIServeWeave/common/idgen"
	"AIServeWeave/common/pricing"
	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/flow"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// A Studio video_generation node whose model a connected node publishes runs
// there (studio_video_node.go). Any other model goes to Volcengine Ark.
//
// Studio 的 video_generation 节点所选模型若由某个已连接的节点发布，就在那里运行
// （studio_video_node.go）；其他模型走火山方舟。

// For Ark the Gateway calls its video generation tasks directly, with the
// Ark key the control plane hands out for the tenant: its own when it saved
// one, the platform's otherwise.
// The node creates a task, asks after it until it ends, and copies the video
// (and its last frame) into the tenant's object storage, since the URLs Ark
// returns expire after about a day. A node that is stopped cancels its task,
// which Ark allows only while the task is still queued.
//
// Usage is ledgered once the task succeeded, as completion tokens under the
// model id, with the attribute credential=tenant|platform: the control plane
// prices both, and charges only the platform key's.
//
// 走方舟时，Gateway 直接调用其视频生成任务，所用 Key 由控制面为该租户给出：租户保存了自己的就用它，否则用平台的。节点创建任务、持续询问直到它
// 结束，然后把视频（及其尾帧）复制进租户的对象存储，因为方舟返回的地址大约一天后就失效。
// 被停止的节点会取消它的任务，方舟只在任务仍在排队时允许取消。
//
// 任务成功后记一次账：以模型 id 记 completion token，并带属性 credential=tenant|platform：
// 控制面对两者都计价，只对平台 Key 扣费。

// Video node handling. / 视频节点处理参数。
const (
	// studioVideoPollInterval is how often a video node asks after its task;
	// studioVideoPollFailures how many failed asks in a row fail it.
	// studioVideoPollInterval 是视频节点询问其任务的间隔；studioVideoPollFailures 是连续
	// 多少次询问失败后令节点失败。
	studioVideoPollInterval = 5 * time.Second
	studioVideoPollFailures = 5
	// studioVideoExpiresAfter is how long Ark may keep a task queued or
	// running: the node's own timeout, so a task nobody waits for anymore
	// does not go on to run and bill. It is also Ark's smallest allowed
	// value.
	// studioVideoExpiresAfter 是方舟让任务排队或执行的最长时长：即节点自己的超时，使没有人
	// 再等待的任务不会继续执行并计费。它也是方舟允许的最小值。
	studioVideoExpiresAfter = flow.DefaultVideoNodeTimeout
	// studioVideoCancelTimeout bounds cancelling a task whose node was
	// stopped.
	// studioVideoCancelTimeout 限制取消一个节点已被停止的任务所用的时间。
	studioVideoCancelTimeout = 10 * time.Second
)

// Failure codes of the video node, on top of the artifact nodes' own.
// 视频节点的失败码，在产物节点自己的之外。
const (
	codeVideoUnavailable = "video_generation_unavailable"
	codeVideoFailed      = "video_generation_failed"
	codeContentRejected  = "content_rejected"
	codeVideoExpired     = "video_task_expired"
	codeImageMissing     = "image_missing"
)

// GenerateVideo implements flow.Dispatcher.
//
// GenerateVideo 实现 flow.Dispatcher。
func (d studioFlowDispatcher) GenerateVideo(ctx context.Context, call flow.VideoCall) (flow.MediaReply, error) {
	ctx = reqid.WithValue(ctx, reqid.New())
	if !utf8.ValidString(call.Prompt) {
		return flow.MediaReply{}, &flow.Error{Code: codeInvalidInput}
	}
	if candidates := d.h.sched.VideoCandidates(ctx, call.Model); len(candidates) > 0 {
		return d.nodeVideo(ctx, call, candidates)
	}
	identity, _ := IdentityFrom(ctx)
	cred, err := d.h.ark.credential(ctx, identity.TenantID)
	if err != nil {
		if ctx.Err() != nil {
			return flow.MediaReply{}, ctx.Err()
		}
		return flow.MediaReply{}, &flow.Error{Code: flow.CodeUpstream}
	}
	if !cred.Configured {
		return flow.MediaReply{}, &flow.Error{Code: codeVideoUnavailable}
	}
	if !cred.allows(call.Model) {
		return flow.MediaReply{}, &flow.Error{Code: codeModelUnavailable}
	}
	// The result has to be kept somewhere before anything is paid for.
	// 在为任何东西付费之前，先确认结果有地方存放。
	target, err := d.h.files.writer(ctx, identity.TenantID)
	if err != nil || target.backend == nil {
		return flow.MediaReply{}, &flow.Error{Code: codeArtifactStorage}
	}
	req := arkvideo.TaskRequest{
		Model: call.Model, Prompt: call.Prompt, Resolution: call.Resolution, Ratio: call.Ratio,
		Duration: int64(call.Duration), GenerateAudio: call.GenerateAudio, Watermark: call.Watermark,
		OutputFormat: call.OutputFormat, ReturnLastFrame: true, ExpiresAfter: studioVideoExpiresAfter,
	}
	slots := []struct{ role, id string }{{arkvideo.RoleFirstFrame, call.FirstFrame}, {arkvideo.RoleLastFrame, call.LastFrame}}
	for _, id := range call.ReferenceImages {
		slots = append(slots, struct{ role, id string }{arkvideo.RoleReferenceImage, id})
	}
	for _, slot := range slots {
		if slot.id == "" {
			continue
		}
		url, err := d.imageDataURL(ctx, identity.TenantID, slot.id)
		if err != nil {
			return flow.MediaReply{}, err
		}
		req.Images = append(req.Images, arkvideo.Image{Role: slot.role, URL: url})
	}
	// Links go to Ark as they are, after the images of the run; Ark fetches
	// them, the Gateway never does.
	// 链接排在本次运行的图片之后原样交给方舟；由方舟获取，Gateway 从不访问。
	for _, link := range call.ReferenceImageURLs {
		req.Images = append(req.Images, arkvideo.Image{Role: arkvideo.RoleReferenceImage, URL: link})
	}
	for _, link := range call.ReferenceVideoURLs {
		req.Videos = append(req.Videos, arkvideo.Media{Role: arkvideo.RoleReferenceVideo, URL: link})
	}
	for _, link := range call.ReferenceAudioURLs {
		req.Audios = append(req.Audios, arkvideo.Media{Role: arkvideo.RoleReferenceAudio, URL: link})
	}

	client := d.h.ark.client(cred)
	var taskID string
	if qerr := d.h.withQuota(ctx, func(ctx context.Context) { taskID, err = client.Create(ctx, req) }); qerr != nil {
		return flow.MediaReply{}, &flow.Error{Code: codeRateLimited}
	}
	if err != nil {
		return flow.MediaReply{}, arkFailure(ctx, err)
	}
	task, err := d.awaitVideo(ctx, client, taskID)
	if err != nil {
		if ctx.Err() != nil {
			d.cancelVideo(ctx, client, taskID)
			return flow.MediaReply{}, ctx.Err()
		}
		return flow.MediaReply{}, err
	}
	// Ark bills a task once it succeeded, whatever happens to the copy.
	// 任务成功后方舟即计费，无论复制结果如何。
	d.ledgerVideo(ctx, cred, call.Model, task)
	reply := flow.MediaReply{Usage: flow.Usage{CompletionTokens: task.CompletionTokens}}
	if task.VideoURL == "" {
		return reply, &flow.Error{Code: flow.CodeNoVideo}
	}
	video, err := d.storeVideoResult(ctx, target, task.VideoURL, fileKindVideo)
	if err != nil {
		return reply, err
	}
	reply.Artifacts = append(reply.Artifacts, video)
	if task.LastFrameURL != "" {
		// The last frame is a convenience; losing it does not fail the node.
		// 尾帧只是附带的便利；丢失它不令节点失败。
		if frame, err := d.storeVideoResult(ctx, target, task.LastFrameURL, fileKindImage); err == nil {
			reply.Artifacts = append(reply.Artifacts, frame)
		} else if ctx.Err() != nil {
			return reply, ctx.Err()
		}
	}
	return reply, nil
}

// imageDataURL reads one image of the run and returns it as a data: URL
// Ark accepts in place of a link.
//
// imageDataURL 读取本次运行的一张图片，并以方舟可代替链接接受的 data: URL 返回。
func (d studioFlowDispatcher) imageDataURL(ctx context.Context, tenantID, id string) (string, error) {
	body, _, err := d.openFile(ctx, tenantID, id)
	if err != nil {
		var fe *flow.Error
		if errors.As(err, &fe) && fe.Code == codeStudioArtifactMissing {
			return "", &flow.Error{Code: codeImageMissing}
		}
		return "", err
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &flow.Error{Code: codeArtifactStorage}
	}
	return imageDataURL(data)
}

// imageDataURL returns an image as a data: URL.
// imageDataURL 以 data: URL 返回一张图片。
func imageDataURL(data []byte) (string, error) {
	contentType := http.DetectContentType(data)
	if !strings.HasPrefix(contentType, "image/") || contentType == "image/svg+xml" {
		return "", &flow.Error{Code: codeInvalidInput}
	}
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// awaitVideo asks after taskID until it ends, tolerating a few failed asks
// in a row before giving up. It returns the succeeded task.
//
// awaitVideo 持续询问 taskID 直到它结束；放弃之前容忍连续几次询问失败。返回成功的任务。
func (d studioFlowDispatcher) awaitVideo(ctx context.Context, client arkVideoClient, taskID string) (arkvideo.Task, error) {
	failures := 0
	for {
		task, err := client.Get(ctx, taskID)
		if ctx.Err() != nil {
			return arkvideo.Task{}, ctx.Err()
		}
		switch {
		case err != nil:
			if failures++; failures >= studioVideoPollFailures || arkvideo.IsKind(err, arkvideo.KindNotFound) || arkvideo.IsKind(err, arkvideo.KindAuth) {
				d.h.logger.Warn("asking after a studio video task failed", slog.String("run_id", d.session), slog.String("task_id", taskID), slog.Any("error", err))
				return arkvideo.Task{}, &flow.Error{Code: flow.CodeUpstream}
			}
		case task.Status == arkvideo.StatusSucceeded:
			return task, nil
		case task.Status == arkvideo.StatusFailed:
			d.h.logger.Info("a studio video task failed", slog.String("run_id", d.session), slog.String("task_id", taskID), slog.String("code", task.ErrorCode))
			if arkvideo.ContentRejected(task.ErrorCode) {
				return arkvideo.Task{}, &flow.Error{Code: codeContentRejected}
			}
			return arkvideo.Task{}, &flow.Error{Code: codeVideoFailed}
		case task.Status == arkvideo.StatusExpired:
			return arkvideo.Task{}, &flow.Error{Code: codeVideoExpired}
		case task.Status == arkvideo.StatusCancelled:
			return arkvideo.Task{}, &flow.Error{Code: codeJobCancelled}
		default:
			failures = 0
		}
		tick, stop := d.h.clock.NewTimer(studioVideoPollInterval)
		select {
		case <-ctx.Done():
			stop()
			return arkvideo.Task{}, ctx.Err()
		case <-tick:
		}
	}
}

// cancelVideo cancels a task whose node was stopped, best effort. Ark
// refuses it once the task is running; the task then runs to the end, or to
// studioVideoExpiresAfter, and is not ledgered.
//
// cancelVideo 尽力取消一个节点已被停止的任务。任务开始执行后方舟会拒绝；该任务随后运行到
// 结束或 studioVideoExpiresAfter，且不记账。
func (d studioFlowDispatcher) cancelVideo(ctx context.Context, client arkVideoClient, taskID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), studioVideoCancelTimeout)
	defer cancel()
	if err := client.Delete(ctx, taskID); err != nil && !arkvideo.IsKind(err, arkvideo.KindConflict) {
		d.h.logger.Warn("cancelling a studio video task failed", slog.String("run_id", d.session), slog.String("task_id", taskID), slog.Any("error", err))
	}
}

// ledgerVideo records a succeeded task's usage. The video tokens are not
// counted against the tenant's tokens-per-minute limit: that limit is sized
// for chat, and one video would exhaust it.
//
// ledgerVideo 记录一个成功任务的用量。视频 token 不计入租户的每分钟 token 限额：该限额按
// 对话设定，一个视频就会把它耗尽。
func (d studioFlowDispatcher) ledgerVideo(ctx context.Context, cred ArkCredential, model string, task arkvideo.Task) {
	credential := pricing.CredentialPlatform
	if cred.Source == ArkSourceTenant {
		credential = pricing.CredentialTenant
	}
	total := task.TotalTokens
	if total < task.CompletionTokens {
		total = task.CompletionTokens
	}
	d.h.ledgerUsage(ctx, scheduler.Candidate{}, runtime.Usage{
		CompletionTokens: int(task.CompletionTokens),
		TotalTokens:      int(total),
		Attributes:       map[string]string{pricing.AttrCredential: credential},
	}, UsageEndpointVideoGeneration, model)
}

// storeVideoResult copies one result URL into target as an artifact of the
// run, streaming.
//
// storeVideoResult 把一个结果地址流式复制进 target，作为本次运行的产物。
func (d studioFlowDispatcher) storeVideoResult(ctx context.Context, target fileTarget, url, kind string) (flow.Artifact, error) {
	body, size, contentType, err := arkvideo.Fetch(ctx, d.h.ark.fetch, url)
	if err != nil {
		if ctx.Err() != nil {
			return flow.Artifact{}, ctx.Err()
		}
		d.h.logger.Warn("downloading a studio video result failed", slog.String("run_id", d.session), slog.Any("error", err))
		if arkvideo.IsKind(err, arkvideo.KindNotFound) {
			return flow.Artifact{}, &flow.Error{Code: codeVideoExpired}
		}
		return flow.Artifact{}, &flow.Error{Code: flow.CodeUpstream}
	}
	defer body.Close()
	return d.storeVideoBody(ctx, target, body, size, contentType, kind)
}

// storeVideoBody streams one result into target as an artifact of the run.
// storeVideoBody 把一个结果流式写入 target，作为本次运行的产物。
func (d studioFlowDispatcher) storeVideoBody(ctx context.Context, target fileTarget, body io.Reader, size int64, contentType, kind string) (flow.Artifact, error) {
	identity, _ := IdentityFrom(ctx)
	head := make([]byte, uploadSniffPeekBytes)
	n, _ := io.ReadFull(body, head)
	head = head[:n]
	if sniffed := sniffedMediaType(head); sniffed != "application/octet-stream" {
		contentType = sniffed
	}
	artifactKind, filename := flow.ArtifactVideo, "video"+videoExtension(contentType)
	if kind == fileKindImage {
		artifactKind, filename = flow.ArtifactImage, "last_frame"+imageExtension(contentType)
	}
	id := studioArtifactPrefix + idgen.New()
	key, ok := studioArtifactKey(identity.TenantID, d.session, id)
	if !ok {
		return flow.Artifact{}, &flow.Error{Code: flow.CodeUpstream}
	}
	if _, err := d.h.files.put(ctx, target, FileRecord{
		ID: id, TenantID: identity.TenantID, ObjectKey: key, BizType: fileBizStudioRun, BizID: d.session,
		Kind: kind, Filename: filename, ContentType: contentType,
	}, io.MultiReader(bytes.NewReader(head), body), size); err != nil {
		if ctx.Err() != nil {
			return flow.Artifact{}, ctx.Err()
		}
		d.h.logger.Warn("storing a studio video result failed", slog.String("run_id", d.session), slog.Any("error", err))
		return flow.Artifact{}, &flow.Error{Code: codeArtifactStorage}
	}
	return flow.Artifact{ID: id, Filename: filename, Kind: artifactKind}, nil
}

// videoExtension is the video file extension for contentType, ".mp4" when
// it names no video type this package treats as one. QuickTime is named
// outright: Go's built-in table lacks it and a host may have no mime.types.
//
// videoExtension 是 contentType 对应的视频扩展名；它不是本包视为视频的类型时为「.mp4」。
// QuickTime 直接列出：Go 内置表没有它，主机上也可能没有 mime.types。
func videoExtension(contentType string) string {
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil && mediaType == "video/quicktime" {
		return ".mov"
	}
	exts, _ := mime.ExtensionsByType(contentType)
	for _, ext := range exts {
		if videoArtifactExtensions[ext] {
			return ext
		}
	}
	return ".mp4"
}

// arkFailure maps a failed task creation to a node failure, or returns
// ctx's error when the node was stopped.
//
// arkFailure 把创建任务的失败映射为节点失败；节点被停止时返回 ctx 的错误。
func arkFailure(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case arkvideo.IsKind(err, arkvideo.KindContentRejected):
		return &flow.Error{Code: codeContentRejected}
	case arkvideo.IsKind(err, arkvideo.KindInvalid):
		return &flow.Error{Code: codeInvalidInput}
	case arkvideo.IsKind(err, arkvideo.KindRateLimited):
		return &flow.Error{Code: codeRateLimited}
	case arkvideo.IsKind(err, arkvideo.KindAuth), arkvideo.IsKind(err, arkvideo.KindNotFound):
		// A rejected key, or a model the key may not use.
		// Key 被拒，或该 Key 不能使用这个模型。
		return &flow.Error{Code: codeVideoUnavailable}
	}
	return &flow.Error{Code: flow.CodeUpstream}
}

// studioVideoModelsJSON answers GET /studio/v1/video-models. Available is
// false when the tenant has neither an Ark key nor a node with a video
// model. Source and FreeForm are about the Ark key only: FreeForm is true
// when the tenant's own is used and any model id may be typed.
//
// studioVideoModelsJSON 是 GET /studio/v1/video-models 的答复。租户既没有可用的方舟 Key、
// 也没有提供视频模型的节点时 Available 为 false。Source 与 FreeForm 只针对方舟 Key：使用
// 租户自己的 Key 时 FreeForm 为 true，可以填写任意模型 id。
type studioVideoModelsJSON struct {
	Data      []studioVideoModelJSON `json:"data"`
	Available bool                   `json:"available"`
	Source    string                 `json:"source,omitempty"`
	FreeForm  bool                   `json:"free_form"`
}

// studioVideoModelJSON is one video model. Source says whose provider
// account pays: with "tenant" nothing is charged and no price is given.
//
// An Ark model is billed by output tokens: OutputMicroPerM is what the
// tenant pays per million. A node's model is billed by the second:
// SecondMicroPerM is what the tenant pays per million seconds at each
// resolution, and Profile what the model accepts. A price that is not set,
// or could not be read, is left out.
//
// studioVideoModelJSON 是一个视频模型。Source 说明由谁的供应商账号付费：为 "tenant" 时
// 不扣费，也不给出单价。
//
// 方舟的模型按输出 token 计费：OutputMicroPerM 是租户每百万 token 支付的微美元。节点的
// 模型按秒计费：SecondMicroPerM 是租户在每种分辨率下每百万秒支付的微美元，Profile 是模型
// 接受的内容。未设置或读不到的单价省略。
type studioVideoModelJSON struct {
	ID              string                `json:"id"`
	Name            string                `json:"name"`
	Source          string                `json:"source"`
	Unit            string                `json:"unit"`
	OutputMicroPerM *int64                `json:"output_micro_per_m,omitempty"`
	SecondMicroPerM map[string]int64      `json:"second_micro_per_m,omitempty"`
	Profile         *runtime.VideoProfile `json:"profile,omitempty"`
}

// Units a video model is billed by. / 视频模型的计费单位。
const (
	videoUnitToken  = "token"
	videoUnitSecond = "second"
)

// videoModels implements GET /studio/v1/video-models: the models connected
// nodes publish, then those of the tenant's Ark key.
//
// videoModels 实现 GET /studio/v1/video-models：先列已连接节点发布的模型，再列租户的方舟
// Key 可用的模型。
func (s *studioFlows) videoModels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	identity, _ := IdentityFrom(ctx)
	out := studioVideoModelsJSON{Data: []studioVideoModelJSON{}}
	priced := []string{}
	listed := map[string]bool{}
	for _, m := range s.h.sched.VideoModels(ctx) {
		candidates := s.h.sched.VideoCandidates(ctx, m.ID)
		profile, ok := nodeVideoProfile(candidates)
		if !ok {
			continue
		}
		item := studioVideoModelJSON{ID: m.ID, Name: m.DisplayName, Source: ArkSourcePlatform, Unit: videoUnitSecond, Profile: &profile}
		if item.Name == "" {
			item.Name = m.ID
		}
		if ownNode(ctx, candidates[0].NodeID) {
			item.Source = ArkSourceTenant
		} else {
			priced = append(priced, m.ID)
		}
		listed[m.ID] = true
		out.Data = append(out.Data, item)
	}
	cred, err := s.h.ark.credential(ctx, identity.TenantID)
	if err != nil {
		if len(out.Data) == 0 {
			writeStudioError(w, http.StatusServiceUnavailable, "unavailable", "the video models could not be read")
			return
		}
		cred = ArkCredential{}
	}
	if cred.Configured {
		out.Source, out.FreeForm = cred.Source, cred.Source == ArkSourceTenant
		for _, m := range cred.Models {
			if listed[m] {
				// GenerateVideo prefers the node, so the entry is the node's.
				// GenerateVideo 优先使用节点，因此保留节点的那一项。
				continue
			}
			if cred.Source == ArkSourcePlatform {
				priced = append(priced, m)
			}
			out.Data = append(out.Data, studioVideoModelJSON{ID: m, Name: m, Source: cred.Source, Unit: videoUnitToken})
		}
	}
	out.Available = cred.Configured || len(out.Data) > 0
	// Prices only inform an estimate; the list stands without them.
	// 单价只用于估算；读不到时列表照常返回。
	prices := s.modelPrices(r, priced)
	for i := range out.Data {
		item := &out.Data[i]
		items := prices[item.ID]
		if len(items) == 0 {
			continue
		}
		if item.Unit == videoUnitToken {
			if price, ok := unitPrice(items, pricing.MeterOutput); ok {
				item.OutputMicroPerM = &price
			}
			continue
		}
		for _, resolution := range item.Profile.Resolutions {
			if price, ok := unitPrice(items, runtime.VideoMeter(resolution)); ok {
				if item.SecondMicroPerM == nil {
					item.SecondMicroPerM = map[string]int64{}
				}
				item.SecondMicroPerM[resolution] = price
			}
		}
	}
	writeStudioJSON(w, http.StatusOK, out)
}

// modelPrices reads what r's tenant pays for models, or nothing when it
// cannot.
//
// modelPrices 读取 r 的租户为 models 支付的单价；读不到时为空。
func (s *studioFlows) modelPrices(r *http.Request, models []string) map[string][]StudioPriceItem {
	if len(models) == 0 {
		return nil
	}
	prices, err := s.store.ModelPrices(r.Context(), studioOwnerOf(r), models)
	if err != nil {
		s.logger.Warn("reading studio media model prices failed", slog.Any("error", err))
		return nil
	}
	return prices
}
