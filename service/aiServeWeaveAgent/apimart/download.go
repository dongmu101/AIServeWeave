package apimart

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"

	"AIServeWeave/common/runtime"
)

// No proxy, cookies, redirects or API authorization on temporary result links.
// Validate the actual address used to connect, including after DNS resolution.
func downloadClient() *http.Client {
	t := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" {
			return nil, fail(runtime.ErrorProtocol)
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			ip = ip.Unmap()
			if !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("64:ff9b::/96").Contains(ip) {
				continue
			}
			conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, fail(runtime.ErrorConnection)
	}, IdleConnTimeout: 30 * time.Second}
	return &http.Client{Transport: t, Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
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
