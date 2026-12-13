package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// SMTP security modes. / SMTP 加密方式。
const (
	// SMTPStartTLS upgrades a plain connection with STARTTLS and refuses a
	// server that does not offer it. Usually port 587.
	// SMTPStartTLS 用 STARTTLS 升级明文连接，服务器不支持时拒绝发送。通常为 587 端口。
	SMTPStartTLS = "starttls"
	// SMTPTLS speaks TLS from the first byte. Usually port 465.
	// SMTPTLS 从第一个字节起使用 TLS。通常为 465 端口。
	SMTPTLS = "tls"
	// SMTPNone sends in the clear. It is only for a relay on a trusted
	// network; credentials are never sent over it.
	// SMTPNone 以明文发送，只用于可信网络内的中继；不会经它发送凭据。
	SMTPNone = "none"
)

// SMTPConfig configures an SMTP sender. Username may be empty for a relay
// that needs no login.
//
// SMTPConfig 配置 SMTP 发送器。不需要登录的中继可以不填 Username。
type SMTPConfig struct {
	Host        string
	Port        int
	Username    string
	Password    string
	Security    string
	SenderEmail string
	SenderName  string
	// Timeout bounds the whole conversation; zero uses DefaultTimeout.
	// Timeout 限定整次会话的时长；为零时使用 DefaultTimeout。
	Timeout time.Duration
	// TLSConfig overrides the TLS settings, for tests. ServerName defaults
	// to Host.
	// TLSConfig 覆盖 TLS 设置，用于测试。ServerName 默认为 Host。
	TLSConfig *tls.Config
}

// SMTP sends through an SMTP server with the standard library's net/smtp.
//
// SMTP 使用标准库 net/smtp 经 SMTP 服务器发送。
type SMTP struct {
	cfg SMTPConfig
}

// NewSMTP checks cfg and returns an SMTP sender.
//
// NewSMTP 检查 cfg 并返回 SMTP 发送器。
func NewSMTP(cfg SMTPConfig) (*SMTP, error) {
	cfg.Host = strings.TrimSpace(cfg.Host)
	if cfg.Host == "" {
		return nil, errors.New("mailer: SMTP host is empty")
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		return nil, errors.New("mailer: SMTP port is out of range")
	}
	switch cfg.Security {
	case SMTPStartTLS, SMTPTLS:
	case SMTPNone:
		if cfg.Username != "" {
			return nil, errors.New("mailer: SMTP login needs starttls or tls")
		}
	default:
		return nil, errors.New("mailer: unknown SMTP security mode")
	}
	if strings.TrimSpace(cfg.SenderEmail) == "" {
		return nil, errors.New("mailer: SMTP sender email is empty")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	return &SMTP{cfg: cfg}, nil
}

// SMTPError is a refusal from the SMTP server. Only the reply code is kept:
// the server's text often names the recipient.
//
// SMTPError 是 SMTP 服务器的拒绝。只保留应答码：服务器的文本常常带有收件人。
type SMTPError struct {
	Stage string
	Code  int
}

func (e *SMTPError) Error() string {
	if e.Code == 0 {
		return "mailer: SMTP " + e.Stage + " failed"
	}
	return fmt.Sprintf("mailer: SMTP %s answered %d", e.Stage, e.Code)
}

// smtpFailure reduces err to what may be logged.
//
// smtpFailure 把 err 缩减为可以写进日志的内容。
func smtpFailure(stage string, err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return &SMTPError{Stage: stage, Code: reply.Code}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("mailer: SMTP %s timed out", stage)
	}
	return &SMTPError{Stage: stage}
}

// Send implements Sender.
func (s *SMTP) Send(ctx context.Context, msg Message) error {
	body, err := s.compose(msg)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(s.cfg.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	tlsConfig := s.tlsConfig()

	dialer := &net.Dialer{Deadline: deadline}
	var conn net.Conn
	if s.cfg.Security == SMTPTLS {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("mailer: connecting to the SMTP server: %w", err)
	}
	_ = conn.SetDeadline(deadline)
	// Closing the connection when ctx ends unblocks any read in progress.
	// ctx 结束时关闭连接，以解除正在进行的读操作。
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	client, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return smtpFailure("greeting", err)
	}
	defer client.Close()

	if s.cfg.Security == SMTPStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("mailer: the SMTP server does not offer STARTTLS")
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return smtpFailure("starttls", err)
		}
	}
	if s.cfg.Username != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return errors.New("mailer: the SMTP server does not offer AUTH")
		}
		if err := client.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)); err != nil {
			return smtpFailure("auth", err)
		}
	}
	if err := client.Mail(s.cfg.SenderEmail); err != nil {
		return smtpFailure("mail from", err)
	}
	if err := client.Rcpt(msg.To); err != nil {
		return smtpFailure("rcpt to", err)
	}
	w, err := client.Data()
	if err != nil {
		return smtpFailure("data", err)
	}
	if _, err := w.Write(body); err != nil {
		_ = w.Close()
		return smtpFailure("data", err)
	}
	if err := w.Close(); err != nil {
		return smtpFailure("data", err)
	}
	if err := client.Quit(); err != nil {
		// The message was accepted at the end of DATA; a failed QUIT does
		// not undo that.
		// 邮件在 DATA 结束时已被接受；QUIT 失败不会撤销它。
		return nil
	}
	return nil
}

func (s *SMTP) tlsConfig() *tls.Config {
	if s.cfg.TLSConfig != nil {
		c := s.cfg.TLSConfig.Clone()
		if c.ServerName == "" {
			c.ServerName = s.cfg.Host
		}
		return c
	}
	return &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}
}

// compose renders msg as a multipart/alternative MIME message.
//
// compose 把 msg 渲染为 multipart/alternative 格式的 MIME 邮件。
func (s *SMTP) compose(msg Message) ([]byte, error) {
	for _, field := range []string{msg.To, msg.Subject, s.cfg.SenderEmail, s.cfg.SenderName} {
		if strings.ContainsAny(field, "\r\n") {
			return nil, errors.New("mailer: a header holds a line break")
		}
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	boundary := "aisw-" + hex.EncodeToString(random[:])
	domain := s.cfg.SenderEmail[strings.LastIndexByte(s.cfg.SenderEmail, '@')+1:]

	from := (&mail.Address{Name: s.cfg.SenderName, Address: s.cfg.SenderEmail}).String()
	var b bytes.Buffer
	header := func(name, value string) { b.WriteString(name + ": " + value + "\r\n") }
	header("From", from)
	header("To", (&mail.Address{Address: msg.To}).String())
	header("Subject", mime.BEncoding.Encode("utf-8", msg.Subject))
	header("Date", time.Now().UTC().Format(time.RFC1123Z))
	header("Message-ID", "<"+base64.RawURLEncoding.EncodeToString(random[:])+"@"+domain+">")
	header("MIME-Version", "1.0")
	header("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	b.WriteString("\r\n")

	part := func(contentType, content string) error {
		b.WriteString("--" + boundary + "\r\n")
		b.WriteString("Content-Type: " + contentType + "; charset=utf-8\r\n")
		b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		w := quotedprintable.NewWriter(&b)
		if _, err := w.Write([]byte(content)); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		b.WriteString("\r\n")
		return nil
	}
	if msg.Text != "" {
		if err := part("text/plain", msg.Text); err != nil {
			return nil, err
		}
	}
	if msg.HTML != "" {
		if err := part("text/html", msg.HTML); err != nil {
			return nil, err
		}
	}
	b.WriteString("--" + boundary + "--\r\n")
	return b.Bytes(), nil
}
