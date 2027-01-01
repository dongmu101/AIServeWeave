package scheduler

import (
	"context"
	"io"

	"AIServeWeave/common/runtime"
)

// ChatStreamCandidates ranks the nodes that published model with streamed
// chat. A model admitModel limits to the caller's own nodes ranks only those.
//
// ChatStreamCandidates 对以流式聊天能力发布了 model 的节点排序。被 admitModel 限定为自有
// 节点的模型只对自有节点排序。
func (s *Scheduler) ChatStreamCandidates(ctx context.Context, model string) []Candidate {
	ctx, _ = admitModel(ctx, model)
	return s.candidates(ctx, model, runtime.CapabilityChatStream)
}

// ImageCandidates ranks the nodes that published model with image generation.
// Image models carry no chat capability, so this never selects a chat model.
// A model admitModel limits to the caller's own nodes ranks only those.
//
// ImageCandidates 对以图像生成能力发布了 model 的节点排序。图像模型不带聊天能力，
// 因此这里永远不会选中聊天模型。被 admitModel 限定为自有节点的模型只对自有节点排序。
func (s *Scheduler) ImageCandidates(ctx context.Context, model string) []Candidate {
	ctx, _ = admitModel(ctx, model)
	return s.candidates(ctx, model, runtime.CapabilityImageGeneration)
}

// ImageEditCandidates ranks the nodes that published model as taking
// reference images (CapabilityImageEdit). A request with reference images is
// dispatched only to these, so a runtime that would ignore them is never
// chosen.
//
// ImageEditCandidates 对以接受参考图（CapabilityImageEdit）发布了 model 的节点排序。
// 带参考图的请求只派发给它们，因此会忽略参考图的运行时永远不会被选中。
func (s *Scheduler) ImageEditCandidates(ctx context.Context, model string) []Candidate {
	ctx, _ = admitModel(ctx, model)
	return s.candidates(ctx, model, runtime.CapabilityImageEdit)
}

// VideoCandidates ranks the nodes that published model as a hosted video
// model. The caller submits to one of them with SubmitWorkflowTo and stays
// there: a video is charged for when the provider accepts it.
//
// VideoCandidates 对以托管视频模型发布了 model 的节点排序。调用方用 SubmitWorkflowTo 提交
// 到其中一个并固定在那里：供应商一接受视频任务就会计费。
func (s *Scheduler) VideoCandidates(ctx context.Context, model string) []Candidate {
	ctx, ok := admitModel(ctx, model)
	if !ok {
		return nil
	}
	return s.candidates(ctx, model, runtime.CapabilityVideoGeneration)
}

// imageCapability is the capability a request needs: image_edit when it
// carries reference images, image_generation otherwise.
// imageCapability 是请求需要的能力：带参考图时为 image_edit，否则为 image_generation。
func imageCapability(req runtime.ImageRequest) runtime.Capability {
	if req.Studio != nil {
		return runtime.CapabilityImageStudio
	}
	if len(req.Images) > 0 {
		return runtime.CapabilityImageEdit
	}
	return runtime.CapabilityImageGeneration
}

// GenerateImage dispatches req and returns the image's metadata together with
// a stream positioned at its first byte chunk. OpenAI, Alibaba, APIMart and
// Studio edits may incur charges before metadata arrives, so never replay them.
// Other retryable failures may switch candidates only before metadata.
//
// GenerateImage 派发 req，返回图像元数据，以及一个已定位到第一个字节分块的流。
// OpenAI、阿里云百炼、APIMart 和 Studio 编辑在元数据返回前就可能产生费用，派发失败后不再重试。
// 其他可重试的失败只在收到元数据前换候选。
func (s *Scheduler) GenerateImage(ctx context.Context, req runtime.ImageRequest) (runtime.ImageMeta, runtime.Stream[runtime.ImageEvent], Candidate, error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return runtime.ImageMeta{}, nil, Candidate{}, ErrModelNotAllowed
	}
	capability := imageCapability(req)
	candidates := s.candidates(ctx, req.Model, capability)
	s.metrics.Selection(capability, len(candidates))
	if len(candidates) == 0 {
		return runtime.ImageMeta{}, nil, Candidate{}, s.noCandidatesFor(ctx, req.Model, capability)
	}
	var lastErr error
	var cooled cooledCandidates
	attempts := 0
	for _, c := range candidates {
		if !s.candidateAllowed(ctx, c) {
			lastErr = ErrNodeNotAllowed
			continue
		}
		if s.skipCooling(c, &cooled) {
			continue
		}
		attempts++
		attempt := req
		attempt.Model = c.Model
		stream, err := s.server.Runtime(c.NodeID, c.RuntimeID).GenerateImage(ctx, attempt)
		if err == nil {
			var first runtime.ImageEvent
			first, err = stream.Recv()
			if err == nil && first.Meta == nil {
				err = &runtime.RuntimeError{Code: runtime.ErrorProtocol, RuntimeID: c.RuntimeID, Message: "image stream did not start with metadata"}
			}
			if err == io.EOF {
				err = &runtime.RuntimeError{Code: runtime.ErrorProtocol, RuntimeID: c.RuntimeID, Message: "image stream ended before metadata"}
			}
			if err == nil {
				s.record(c, nil)
				s.metrics.Dispatch(c, nil)
				s.logDispatchAttempt(ctx, "image_generate", c, nil, attempts)
				if runtime.IsManagedCLI(c.Kind) {
					stream = trackQuota(s, c, stream)
				}
				return *first.Meta, stream, c, nil
			}
			_ = stream.Close()
		}
		err = dispatchFailure(c, err)
		s.record(c, err)
		s.metrics.Dispatch(c, err)
		s.logDispatchAttempt(ctx, "image_generate", c, err, attempts)
		if cooled.heldBeforeStart(err) {
			continue
		}
		lastErr = err
		if c.Kind == runtime.KindOpenAI || c.Kind == runtime.KindQwen || c.Model == runtime.APIMartModel || req.Studio != nil || !allowRetry(c, err, retryable(err)) {
			return runtime.ImageMeta{}, nil, c, err
		}
		s.metrics.Retry(capability)
	}
	return runtime.ImageMeta{}, nil, Candidate{}, cooled.or(lastErr)
}

func (s *Scheduler) StudioImageCandidates(ctx context.Context, model string) []Candidate {
	ctx, ok := admitModel(ctx, model)
	if !ok {
		return nil
	}
	return s.candidates(ctx, model, runtime.CapabilityImageStudio)
}
