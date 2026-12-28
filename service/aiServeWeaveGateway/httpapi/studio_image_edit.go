package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"strconv"

	"AIServeWeave/common/idgen"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/flow"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// A public route may be an alias. Don't expose physical IDs or advertise
// capabilities of one provider for a route shared with another.
func imageProvider(candidates []scheduler.Candidate) string {
	if len(candidates) == 0 {
		return ""
	}
	kind := candidates[0].Kind
	for _, c := range candidates {
		if c.Kind != kind {
			return "mixed"
		}
	}
	switch kind {
	case runtime.KindOpenAI, runtime.KindAPIMart:
		return string(kind)
	}
	return ""
}

func imageProfile(candidates []scheduler.Candidate) *studioImageProfile {
	p := &studioImageProfile{MaxReferences: 14, MaxBytes: runtime.StudioReferenceLimit, MaxFile: runtime.StudioFileLimit}
	switch imageProvider(candidates) {
	case "openai":
		p.Modes = []string{"generate", "mask"}
		p.Ratios = []string{"auto", "1:1", "3:2", "2:3"}
		p.Resolutions = []string{"1K", "2K"}
		p.MaxCount = 1
		p.Transparent = true
		for _, c := range candidates {
			if !runtime.OpenAIImageTransparent(c.Model) {
				p.Transparent = false
			}
			if !runtime.OpenAIImageCustomSize(c.Model) {
				p.Resolutions = []string{"1K"}
			}
		}
	case "apimart":
		p.Modes = []string{"generate", "mask", "layers", "svg", "upscale"}
		p.Ratios = runtime.StudioRatios
		p.Resolutions = []string{"1K", "2K", "4K", "8K"}
		p.MaxCount = 4
		p.Transparent = true
	default:
		return nil
	}
	return p
}

func studioOptionsAllowed(candidates []scheduler.Candidate, o runtime.StudioImageOptions) bool {
	if imageProfile(candidates) == nil {
		return false
	}
	for _, c := range candidates {
		if c.Kind == runtime.KindOpenAI && !runtime.OpenAIStudioOptions(c.Model, o) {
			return false
		}
	}
	return true
}

type studioImageProfile struct {
	MaxCount      int      `json:"max_count"`
	Transparent   bool     `json:"transparent"`
	Modes         []string `json:"modes"`
	Ratios        []string `json:"ratios"`
	Resolutions   []string `json:"resolutions"`
	MaxReferences int      `json:"max_references"`
	MaxBytes      int      `json:"max_bytes"`
	MaxFile       int      `json:"max_file_bytes"`
}

func (d studioFlowDispatcher) editImage(ctx context.Context, call flow.ImageCall, tenant, keyID string, target fileTarget) (reply flow.MediaReply, err error) {
	o := d.studio
	req := runtime.ImageRequest{Model: call.Model, Prompt: call.Prompt, TenantID: tenant, KeyID: keyID, Studio: o}
	left := int64(runtime.StudioReferenceLimit)
	invalid := &flow.Error{Code: codeInvalidInput}
	for i, id := range call.ReferenceImages {
		mask := o.Mode == "mask" && i == len(call.ReferenceImages)-1
		limit := int64(runtime.StudioFileLimit)
		if !mask {
			limit = min(limit, left)
		}
		b, e := d.readReference(ctx, tenant, id, limit)
		if e != nil {
			return reply, e
		}
		typ := runtime.ImageInputType(b)
		if mask {
			if typ != "image/png" {
				return reply, invalid
			}
			req.Mask = b
			continue
		}
		if typ == "" {
			return reply, invalid
		}
		left -= int64(len(b))
		req.Images = append(req.Images, runtime.ImageInput{ContentType: typ, Data: b})
	}
	if !o.Valid(req.Prompt, len(req.Images), len(req.Mask) > 0) {
		return reply, invalid
	}
	meta, stream, _, e := d.h.sched.GenerateImage(ctx, req)
	if e != nil {
		return reply, dispatchFailure(ctx, e)
	}
	defer stream.Close()
	saved := map[string]string{}
	defer func() {
		if err != nil {
			for id, k := range saved {
				d.h.files.remove(context.WithoutCancel(ctx), target, id, k)
			}
		}
	}()
	upstream := &flow.Error{Code: flow.CodeUpstream}
	opts, _ := json.Marshal(o)
	reply.ImageOptions = string(opts)
	for i := 0; i < 14; i++ {
		if meta.Size <= 0 || meta.Size > runtime.StudioOutputLimit {
			return reply, upstream
		}
		kind := flow.ArtifactImage
		ext := imageExtension(meta.ContentType)
		if o.Mode == "svg" && i == 0 {
			if meta.ContentType != "image/svg+xml" || meta.Size > 64<<20 {
				return reply, upstream
			}
			kind = flow.ArtifactFile
			ext = ".svg"
		} else if meta.ContentType != "image/png" && meta.ContentType != "image/jpeg" && meta.ContentType != "image/webp" {
			return reply, upstream
		}
		name := o.Mode + "-" + strconv.Itoa(i+1) + ext
		id := studioArtifactPrefix + idgen.New()
		key, ok := studioArtifactKey(tenant, d.session, id)
		if !ok {
			return reply, upstream
		}
		body := &imageStreamReader{stream: stream, left: meta.Size}
		_, e = d.h.files.put(ctx, target, FileRecord{ID: id, TenantID: tenant, ObjectKey: key, BizType: fileBizStudioRun, BizID: d.session, Kind: fileKindImage, Filename: name, ContentType: meta.ContentType}, io.LimitReader(body, meta.Size), meta.Size)
		if e != nil {
			return reply, &flow.Error{Code: codeArtifactStorage}
		}
		saved[id] = key
		if body.left != 0 || len(body.buf) > 0 {
			return reply, upstream
		}
		reply.Artifacts = append(reply.Artifacts, flow.Artifact{ID: id, Filename: name, Kind: kind})
		ev, e := stream.Recv()
		if e == io.EOF {
			if o.Mode == "svg" && i != 1 || o.Mode == "upscale" && i+1 != len(req.Images) {
				return reply, upstream
			}
			return reply, nil
		}
		if e != nil || ev.Meta == nil {
			return reply, upstream
		}
		meta = *ev.Meta
	}
	return reply, upstream
}
