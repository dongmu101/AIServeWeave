package hosted

import (
	"context"
	"strings"
	"unicode/utf8"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/openai"
)

// Only the OpenAI factory exposes ImageRuntime. Other hosted providers retain
// their original interface and discovery rules.
type imageRuntime struct{ *Runtime }

var _ runtime.ImageRuntime = (*imageRuntime)(nil)

func (r *Runtime) isImage(id string) bool {
	return r.base.Config().Kind == runtime.KindOpenAI && runtime.OpenAIImageModel(id)
}

// Unspecified capabilities inherit the runtime profile. Image and chat models
// share credentials, but must never inherit each other's operations.
func setImageCapabilities(caps runtime.CapabilitySet, image bool) {
	if image {
		for c := range caps {
			if c != runtime.CapabilityImageGeneration && c != runtime.CapabilityImageEdit && c != runtime.CapabilityImageStudio {
				caps[c] = runtime.CapabilityEvidence{Capability: c, Level: runtime.SupportUnsupported, Source: runtime.SourceRuntimeProfile}
			}
		}
	}
	for _, c := range []runtime.Capability{runtime.CapabilityImageGeneration, runtime.CapabilityImageEdit, runtime.CapabilityImageStudio} {
		if caps.Resolve(c).Level == runtime.SupportUnsupported {
			continue
		}
		level := runtime.SupportUnsupported
		if image {
			level = runtime.SupportSupported
		}
		caps[c] = runtime.CapabilityEvidence{Capability: c, Level: level, Source: runtime.SourceRuntimeProfile}
	}
}

func (r *imageRuntime) GenerateImage(ctx context.Context, req runtime.ImageRequest) (runtime.Stream[runtime.ImageEvent], error) {
	const op = "image_generate"
	if !r.isImage(req.Model) || !validImageRequest(req) {
		return nil, r.base.Errorf(runtime.ErrorInvalidConfig, op, "invalid OpenAI image request")
	}
	caps := []runtime.Capability{runtime.CapabilityImageGeneration}
	if len(req.Images) > 0 {
		caps = append(caps, runtime.CapabilityImageEdit)
	}
	if req.Studio != nil {
		caps = append(caps, runtime.CapabilityImageStudio)
	}
	release, err := r.base.BeginRequest(op, req.Model, caps...)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, r.base.Config().RequestTimeout)
	defer cancel()
	meta, data, err := openai.GenerateImage(ctx, r.base.Client(), req)
	if err != nil {
		return nil, err
	}
	// The Images API returns a single complete image. Queue slices of that same
	// buffer (no producer goroutine and no second copy of the image).
	stream := runtime.NewChanStream[runtime.ImageEvent](1 + (len(data)+runtime.MaxImageChunkBytes-1)/runtime.MaxImageChunkBytes)
	stream.Send(runtime.ImageEvent{Meta: &meta})
	for len(data) > 0 {
		n := min(len(data), runtime.MaxImageChunkBytes)
		stream.Send(runtime.ImageEvent{Data: data[:n:n]})
		data = data[n:]
	}
	stream.CloseWithError(nil)
	return stream, nil
}

func validImageRequest(req runtime.ImageRequest) bool {
	if strings.TrimSpace(req.Prompt) == "" || len(req.Prompt) > runtime.MaxImagePromptBytes || !utf8.ValidString(req.Prompt) || !runtime.ValidImageSize(req.Size) {
		return false
	}
	if o := req.Studio; o != nil {
		if req.Size != "" || !o.Valid(req.Prompt, len(req.Images), len(req.Mask) > 0) || !runtime.OpenAIStudioOptions(req.Model, *o) || len(req.Mask) > runtime.StudioFileLimit {
			return false
		}
	} else if len(req.Mask) > 0 || !runtime.ValidImageInputs(req.Images) {
		return false
	}
	left := runtime.StudioReferenceLimit
	for _, im := range req.Images {
		left -= len(im.Data)
		if left < 0 || (req.Studio != nil && len(im.Data) > runtime.StudioFileLimit) || im.ContentType == "" || im.ContentType == "image/gif" || runtime.ImageInputType(im.Data) != im.ContentType {
			return false
		}
	}
	return true
}
