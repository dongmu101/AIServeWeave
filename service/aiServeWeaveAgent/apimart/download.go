package apimart

import (
	"context"
	"io"
	"net/http"
	"os"
	"time"

	"AIServeWeave/common/mediafetch"
	"AIServeWeave/common/runtime"
)

// downloadClient is the shared guarded client with this adapter's own overall
// download limit.
// downloadClient 是共用的受保护客户端，加上本适配器自己的整体下载时限。
func downloadClient() *http.Client {
	client := mediafetch.NewClient()
	client.Timeout = 2 * time.Minute
	return client
}

func (a *adapter) send(ctx context.Context, u string, svg, advanced bool, out *runtime.ChanStream[runtime.ImageEvent]) error {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Hostname() == "" {
		return fail(runtime.ErrorProtocol)
	}
	resp, err := a.download.Do(req)
	if err != nil {
		return fail(runtime.ErrorConnection)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fail(runtime.ErrorUpstream)
	}
	limit := int64(runtime.MaxImageBytes)
	if advanced {
		limit = runtime.StudioOutputLimit
	}
	if svg {
		limit = 64 << 20
	}
	if resp.ContentLength > limit {
		return fail(runtime.ErrorResponseTooLarge)
	}
	// Spool one bounded file so even chunked CDN replies have an exact length.
	f, err := os.CreateTemp("", "aisw-image-*")
	if err != nil {
		return fail(runtime.ErrorUpstream)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(resp.Body, limit+1))
	if err != nil || n < 1 || n > limit {
		return fail(runtime.ErrorResponseTooLarge)
	}
	var head [512]byte
	k, _ := f.ReadAt(head[:], 0)
	typ := runtime.ImageInputType(head[:k])
	if svg {
		typ = "image/svg+xml"
	} else if typ == "" {
		return fail(runtime.ErrorProtocol)
	}
	if !out.SendContext(ctx, runtime.ImageEvent{Meta: &runtime.ImageMeta{ContentType: typ, Size: n}}) {
		return runtime.ErrStreamClosed
	}
	for pos := int64(0); pos < n; {
		buf := make([]byte, min(n-pos, runtime.MaxImageChunkBytes))
		if _, err = f.ReadAt(buf, pos); err != nil {
			return fail(runtime.ErrorUpstream)
		}
		if !out.SendContext(ctx, runtime.ImageEvent{Data: buf}) {
			return runtime.ErrStreamClosed
		}
		pos += int64(len(buf))
	}
	return nil
}
