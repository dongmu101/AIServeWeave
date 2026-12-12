package tunnelserver

import (
	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"context"
)

// GenerateImage dispatches one image generation and streams its meta and
// byte chunks as they arrive, holding at most one chunk at a time.
//
// GenerateImage 派发一次图像生成，并随到随转地流式交出元数据与字节分块，同一时刻
// 最多持有一个分块。
func (r *NodeRuntime) GenerateImage(ctx context.Context, req runtime.ImageRequest) (runtime.Stream[runtime.ImageEvent], error) {
	if req.Studio != nil {
		header, err := tunnelwire.MarshalStudioImage(req)
		if err != nil {
			return nil, err
		}
		body := func(send func([]byte) error) error {
			push := func(data []byte) error {
				for len(data) > 0 {
					n := min(len(data), runtime.MaxImageChunkBytes, r.srv.cfg.MaxFrameBytes)
					if err := send(data[:n]); err != nil {
						return err
					}
					data = data[n:]
				}
				return nil
			}
			for _, im := range req.Images {
				if err := push(im.Data); err != nil {
					return err
				}
			}
			return push(req.Mask)
		}
		resp, err := r.srv.Dispatch(ctx, r.request(tunnelv1.Operation_OPERATION_IMAGE_STUDIO, header, body))
		if err != nil {
			return nil, err
		}
		return newResponseStream(resp, tunnelwire.UnmarshalStudioImageEvent), nil
	}
	payload, err := tunnelwire.MarshalImageRequest(req)
	if err != nil {
		return nil, err
	}
	resp, err := r.srv.Dispatch(ctx, r.request(tunnelv1.Operation_OPERATION_IMAGE_GENERATE, payload, nil))
	if err != nil {
		return nil, err
	}
	return newResponseStream(resp, tunnelwire.UnmarshalImageEvent), nil
}
