package tunnelwire

import (
	"io"

	v1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/runtime"
)

func MarshalStudioImage(r runtime.ImageRequest) ([]byte, error) {
	o := r.Studio
	if o == nil || !o.Valid(r.Prompt, len(r.Images), len(r.Mask) > 0) {
		return nil, protocolError("studio image", nil)
	}
	p := &v1.ImageStudioRequest{Model: r.Model, Prompt: r.Prompt, TenantId: r.TenantID, KeyId: r.KeyID, Mode: o.Mode, Ratio: o.Ratio, Resolution: o.Resolution, Background: o.Background, Format: o.Format, Count: int32(o.Count), MaskLength: int64(len(r.Mask))}
	for _, im := range r.Images {
		p.Lengths = append(p.Lengths, int64(len(im.Data)))
	}
	if !studioLengths(p) {
		return nil, protocolError("studio image", nil)
	}
	return marshalPayload(p, "studio image")
}

func studioLengths(p *v1.ImageStudioRequest) bool {
	if p.Model == "" || len(p.Model) > 256 || len(p.TenantId) > 256 || len(p.KeyId) > 256 || len(p.Lengths) > 14 || p.MaskLength < 0 || p.MaskLength > runtime.StudioFileLimit {
		return false
	}
	var n int64
	for _, l := range p.Lengths {
		if l <= 0 || l > runtime.StudioFileLimit {
			return false
		}
		n += l
	}
	return n <= runtime.StudioReferenceLimit
}

func ReadStudioImage(header []byte, body io.Reader) (runtime.ImageRequest, error) {
	var p v1.ImageStudioRequest
	var r runtime.ImageRequest
	invalid := protocolError("studio image", nil)
	if unmarshalPayload(header, &p, "studio image") != nil || !studioLengths(&p) {
		return r, invalid
	}
	o := &runtime.StudioImageOptions{Mode: p.Mode, Ratio: p.Ratio, Resolution: p.Resolution, Format: p.Format, Background: p.Background, Count: int(p.Count)}
	if !o.Valid(p.Prompt, len(p.Lengths), p.MaskLength > 0) {
		return r, invalid
	}
	r = runtime.ImageRequest{Model: p.Model, Prompt: p.Prompt, KeyID: p.KeyId, TenantID: p.TenantId, Studio: o}
	for _, n := range p.Lengths {
		b := make([]byte, n)
		if _, err := io.ReadFull(body, b); err != nil || runtime.ImageInputType(b) == "" {
			return r, invalid
		}
		r.Images = append(r.Images, runtime.ImageInput{Data: b, ContentType: runtime.ImageInputType(b)})
	}
	if p.MaskLength > 0 {
		r.Mask = make([]byte, p.MaskLength)
		if _, err := io.ReadFull(body, r.Mask); err != nil || runtime.ImageInputType(r.Mask) != "image/png" {
			return r, invalid
		}
	}
	if n, err := io.ReadFull(body, make([]byte, 1)); n != 0 || err != io.EOF {
		return r, invalid
	}
	return r, nil
}
