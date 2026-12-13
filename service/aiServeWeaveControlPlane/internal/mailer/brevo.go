package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultBrevoBaseURL is Brevo's production API base.
//
// DefaultBrevoBaseURL 是 Brevo 正式环境的接口基址。
const DefaultBrevoBaseURL = "https://api.brevo.com"

// DefaultTimeout bounds one send. A sign-up waits on it, so it is short.
//
// DefaultTimeout 限制单次发送。注册流程要等它返回，所以设得较短。
const DefaultTimeout = 7 * time.Second

// maxErrorBytes bounds how much of a refusal body is read; Brevo's error
// bodies are a short {"code","message"} object.
//
// maxErrorBytes 限制读取拒绝响应体的字节数；Brevo 的错误体是很短的 {"code","message"}。
const maxErrorBytes = 4 << 10

// maxCodeBytes is the most bytes of Brevo's error code kept in an error.
//
// maxCodeBytes 是错误中保留的 Brevo 错误码最大字节数。
const maxCodeBytes = 64

// BrevoConfig configures a Brevo sender. BaseURL defaults to
// DefaultBrevoBaseURL and HTTPClient to one with DefaultTimeout.
//
// BrevoConfig 配置 Brevo 发送器。BaseURL 默认为 DefaultBrevoBaseURL，HTTPClient 默认
// 使用 DefaultTimeout 超时的客户端。
type BrevoConfig struct {
	APIKey      string
	SenderEmail string
	SenderName  string
	BaseURL     string
	HTTPClient  *http.Client
}

// Brevo sends through Brevo's transactional email API
// (POST /v3/smtp/email). It uses net/http directly; the API is one call and
// the official SDK would add a module for nothing else.
//
// Brevo 通过 Brevo 事务邮件接口（POST /v3/smtp/email）发送。它直接使用 net/http：接口只有
// 一个调用，官方 SDK 只会为此多引入一个模块。
type Brevo struct {
	apiKey string
	sender brevoAddress
	url    string
	client *http.Client
}

// NewBrevo returns a Brevo sender. It refuses an empty key or sender, so a
// misconfiguration fails at start rather than on the first sign-up.
//
// NewBrevo 返回一个 Brevo 发送器。空 key 或空发件人会被拒绝，配置错误因此在启动时而不是第一次
// 注册时暴露。
func NewBrevo(cfg BrevoConfig) (*Brevo, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("mailer: Brevo API key is empty")
	}
	if strings.TrimSpace(cfg.SenderEmail) == "" {
		return nil, errors.New("mailer: Brevo sender email is empty")
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultBrevoBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: DefaultTimeout}
	}
	return &Brevo{
		apiKey: cfg.APIKey,
		sender: brevoAddress{Email: cfg.SenderEmail, Name: cfg.SenderName},
		url:    base + "/v3/smtp/email",
		client: client,
	}, nil
}

type brevoAddress struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type brevoRequest struct {
	Sender      brevoAddress   `json:"sender"`
	To          []brevoAddress `json:"to"`
	Subject     string         `json:"subject"`
	HTMLContent string         `json:"htmlContent,omitempty"`
	TextContent string         `json:"textContent,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
}

// Send implements Sender. Any 2xx is success; Brevo documents 201.
//
// Send 实现 Sender。任何 2xx 都算成功；Brevo 文档写的是 201。
func (b *Brevo) Send(ctx context.Context, msg Message) error {
	body, err := json.Marshal(brevoRequest{
		Sender:      b.sender,
		To:          []brevoAddress{{Email: msg.To}},
		Subject:     msg.Subject,
		HTMLContent: msg.HTML,
		TextContent: msg.Text,
		Tags:        msg.Tags,
	})
	if err != nil {
		return fmt.Errorf("mailer: encoding the Brevo request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("mailer: building the Brevo request: %w", err)
	}
	req.Header.Set("api-key", b.apiKey)
	req.Header.Set("accept", "application/json")
	req.Header.Set("content-type", "application/json")

	resp, err := b.client.Do(req)
	if err != nil {
		// The *url.Error names the URL, which holds neither the key nor the
		// recipient.
		// *url.Error 只带 URL，其中既没有 key 也没有收件人。
		return fmt.Errorf("mailer: calling Brevo: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBytes))
		return nil
	}
	return &BrevoError{Status: resp.StatusCode, Code: brevoErrorCode(resp.Body)}
}

// BrevoError is a refusal from Brevo. Code is Brevo's machine-readable code
// (for example "unauthorized"); the free-text message is dropped because it
// may echo the recipient.
//
// BrevoError 是 Brevo 的拒绝。Code 是 Brevo 的机器可读错误码（例如 "unauthorized"）；
// 自由文本 message 被丢弃，因为它可能回显收件人。
type BrevoError struct {
	Status int
	Code   string
}

func (e *BrevoError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("mailer: Brevo answered HTTP %d", e.Status)
	}
	return fmt.Sprintf("mailer: Brevo answered HTTP %d (%s)", e.Status, e.Code)
}

func brevoErrorCode(body io.Reader) string {
	var parsed struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(body, maxErrorBytes)).Decode(&parsed); err != nil {
		return ""
	}
	code := parsed.Code
	if len(code) > maxCodeBytes {
		code = code[:maxCodeBytes]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, code)
}
