// Package mediafetch downloads the temporary result links media providers
// return (APIMart, Alibaba Cloud Model Studio). Such a link comes from a
// remote response, so it is treated as untrusted: only https on port 443 is
// dialed, only public addresses are, redirects are refused, and no proxy,
// cookie or provider credential is ever attached.
//
// Package mediafetch 下载媒体供应商（APIMart、阿里云百炼）返回的临时结果链接。这种链接
// 来自远端响应，因此按不可信处理：只拨号 443 端口的 https，只连公网地址，拒绝重定向，
// 从不附带代理、cookie 或供应商凭据。
package mediafetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

var (
	// ErrURL means the link is not a plain https URL.
	// ErrURL 表示链接不是普通的 https URL。
	ErrURL = errors.New("mediafetch: result link is not a plain https URL")
	// ErrAddress means no permitted address could be dialed.
	// ErrAddress 表示没有可以拨号的允许地址。
	ErrAddress = errors.New("mediafetch: result host has no reachable public address")
	// ErrExpired means the link no longer resolves to a file.
	// ErrExpired 表示链接已不再指向文件。
	ErrExpired = errors.New("mediafetch: result link expired or was removed")
	// ErrStatus means the host answered with any other non-200 status.
	// ErrStatus 表示主机以其他非 200 状态作答。
	ErrStatus = errors.New("mediafetch: result host refused the download")
	// ErrTooLarge means the file exceeds the caller's limit.
	// ErrTooLarge 表示文件超过调用方的上限。
	ErrTooLarge = errors.New("mediafetch: result exceeds the allowed size")
)

var blocked = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("64:ff9b::/96")}

// allowed reports whether ip is a public unicast address.
// allowed 报告 ip 是否为公网单播地址。
func allowed(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// NewClient returns the guarded client. The address check runs on what is
// actually dialed, after DNS resolution. It has no overall timeout: callers
// bound a download with their context.
//
// NewClient 返回受保护的客户端。地址检查作用于 DNS 解析之后实际拨号的地址。它没有整体
// 超时：由调用方用 context 限制一次下载。
func NewClient() *http.Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil || port != "443" {
				return nil, ErrURL
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if ip = ip.Unmap(); !allowed(ip) {
					continue
				}
				if conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
					return conn, nil
				}
			}
			return nil, ErrAddress
		},
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// CheckURL returns link as the https URL to download, or ErrURL. A plain
// http link is upgraded rather than followed: Alibaba Cloud object storage
// has been documented to return http links for objects it also serves over
// https, and the signature does not cover the scheme.
//
// CheckURL 返回要下载的 https URL，否则返回 ErrURL。明文 http 链接会被升级而不是照用：
// 阿里云对象存储有返回 http 链接的文档示例，而同一对象也可经 https 访问，签名不覆盖协议。
func CheckURL(link string) (string, error) {
	u, err := url.Parse(link)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Opaque != "" {
		return "", ErrURL
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && u.Port() == "":
		u.Scheme = "https"
	default:
		return "", ErrURL
	}
	return u.String(), nil
}

// Open starts downloading link with client and returns its body, size (-1
// when unknown) and declared content type. limit <= 0 means unlimited; a body
// that outgrows it fails its read with ErrTooLarge. Errors never carry the
// link, whose query holds a signature.
//
// Open 用 client 开始下载 link，返回响应体、大小（未知为 -1）与声明的内容类型。
// limit <= 0 表示不限；超出上限的响应体在读取时以 ErrTooLarge 失败。错误从不携带链接，
// 因为其查询串含有签名。
func Open(ctx context.Context, client *http.Client, link string, limit int64) (io.ReadCloser, int64, string, error) {
	target, err := CheckURL(link)
	if err != nil {
		return nil, 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, "", ErrURL
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, "", ctx.Err()
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, 0, "", fmt.Errorf("mediafetch: download: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			return nil, 0, "", ErrExpired
		}
		return nil, 0, "", fmt.Errorf("%w (HTTP %d)", ErrStatus, resp.StatusCode)
	}
	if limit > 0 {
		if resp.ContentLength > limit {
			_ = resp.Body.Close()
			return nil, 0, "", ErrTooLarge
		}
		return &limited{ReadCloser: resp.Body, left: limit}, resp.ContentLength, resp.Header.Get("Content-Type"), nil
	}
	return resp.Body, resp.ContentLength, resp.Header.Get("Content-Type"), nil
}

// limited fails with ErrTooLarge instead of silently truncating.
// limited 以 ErrTooLarge 失败，而不是悄悄截断。
type limited struct {
	io.ReadCloser
	left int64
}

func (l *limited) Read(p []byte) (int, error) {
	if int64(len(p)) > l.left+1 {
		p = p[:l.left+1]
	}
	n, err := l.ReadCloser.Read(p)
	if int64(n) > l.left {
		return 0, ErrTooLarge
	}
	l.left -= int64(n)
	return n, err
}
