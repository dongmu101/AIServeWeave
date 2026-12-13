package mailer

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"math/big"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

// selfSigned returns a certificate for 127.0.0.1 and a pool that trusts it.
func selfSigned(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

// fakeSMTP is a minimal SMTP server: EHLO, STARTTLS, AUTH PLAIN, MAIL,
// RCPT, DATA and QUIT. It records what it was told.
type fakeSMTP struct {
	cert       tls.Certificate
	implicit   bool
	starttls   bool
	rejectRcpt bool

	mu    sync.Mutex
	auth  string
	from  string
	rcpt  string
	data  string
	ln    net.Listener
	tlsOn bool
}

func (f *fakeSMTP) start(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if f.implicit {
		ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{f.cert}})
	}
	f.ln = ln
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func (f *fakeSMTP) serve(conn net.Conn) {
	defer conn.Close()
	tp := textproto.NewConn(conn)
	secure := f.implicit
	_ = tp.PrintfLine("220 fake ESMTP")
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		switch verb {
		case "EHLO", "HELO":
			lines := []string{"250-fake"}
			if f.starttls && !secure {
				lines = append(lines, "250-STARTTLS")
			}
			if secure {
				lines = append(lines, "250-AUTH PLAIN")
			}
			lines = append(lines, "250 8BITMIME")
			for _, l := range lines {
				_ = tp.PrintfLine("%s", l)
			}
		case "STARTTLS":
			_ = tp.PrintfLine("220 go ahead")
			tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{f.cert}})
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			tp = textproto.NewConn(conn)
			secure = true
			f.mu.Lock()
			f.tlsOn = true
			f.mu.Unlock()
		case "AUTH":
			parts := strings.Fields(line)
			if len(parts) == 3 {
				decoded, _ := base64.StdEncoding.DecodeString(parts[2])
				f.mu.Lock()
				f.auth = string(decoded)
				f.mu.Unlock()
			}
			_ = tp.PrintfLine("235 ok")
		case "MAIL":
			f.mu.Lock()
			f.from = line
			f.mu.Unlock()
			_ = tp.PrintfLine("250 ok")
		case "RCPT":
			if f.rejectRcpt {
				_ = tp.PrintfLine("550 5.1.1 <%s>: user unknown", strings.Trim(strings.TrimPrefix(line, "RCPT TO:"), "<>"))
				continue
			}
			f.mu.Lock()
			f.rcpt = line
			f.mu.Unlock()
			_ = tp.PrintfLine("250 ok")
		case "DATA":
			_ = tp.PrintfLine("354 go")
			data, err := tp.ReadDotLines()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.data = strings.Join(data, "\n")
			f.mu.Unlock()
			_ = tp.PrintfLine("250 queued")
		case "QUIT":
			_ = tp.PrintfLine("221 bye")
			return
		default:
			_ = tp.PrintfLine("250 ok")
		}
	}
}

func testMessage() Message {
	return Message{To: "ann@example.com", Subject: "注册验证码 / code", Text: "code 123456", HTML: "<p>123456</p>"}
}

func TestSMTPStartTLSWithLogin(t *testing.T) {
	cert, pool := selfSigned(t)
	server := &fakeSMTP{cert: cert, starttls: true}
	port := server.start(t)

	sender, err := NewSMTP(SMTPConfig{
		Host: "127.0.0.1", Port: port, Username: "mailer", Password: "s3cret", Security: SMTPStartTLS,
		SenderEmail: "no-reply@example.com", SenderName: "AISW", TLSConfig: &tls.Config{RootCAs: pool},
	})
	if err != nil {
		t.Fatalf("NewSMTP: %v", err)
	}
	if err := sender.Send(context.Background(), testMessage()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if !server.tlsOn {
		t.Error("the conversation was not upgraded with STARTTLS")
	}
	if server.auth != "\x00mailer\x00s3cret" {
		t.Errorf("AUTH PLAIN = %q", server.auth)
	}
	if !strings.Contains(server.from, "no-reply@example.com") || !strings.Contains(server.rcpt, "ann@example.com") {
		t.Errorf("envelope = %q / %q", server.from, server.rcpt)
	}
	for _, want := range []string{"multipart/alternative", "=?utf-8?b?", "123456", "From: \"AISW\" <no-reply@example.com>"} {
		if !strings.Contains(server.data, want) {
			t.Errorf("message lacks %q:\n%s", want, server.data)
		}
	}
}

func TestSMTPImplicitTLS(t *testing.T) {
	cert, pool := selfSigned(t)
	server := &fakeSMTP{cert: cert, implicit: true}
	port := server.start(t)
	sender, err := NewSMTP(SMTPConfig{
		Host: "127.0.0.1", Port: port, Username: "u", Password: "p", Security: SMTPTLS,
		SenderEmail: "no-reply@example.com", TLSConfig: &tls.Config{RootCAs: pool},
	})
	if err != nil {
		t.Fatalf("NewSMTP: %v", err)
	}
	if err := sender.Send(context.Background(), testMessage()); err != nil {
		t.Fatalf("Send: %v", err)
	}
}

func TestSMTPRefusesServerWithoutStartTLS(t *testing.T) {
	cert, _ := selfSigned(t)
	server := &fakeSMTP{cert: cert}
	port := server.start(t)
	sender, _ := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: port, Security: SMTPStartTLS, SenderEmail: "no-reply@example.com"})
	if err := sender.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("Send succeeded without STARTTLS")
	}
}

func TestSMTPRefusalKeepsOnlyTheCode(t *testing.T) {
	cert, _ := selfSigned(t)
	server := &fakeSMTP{cert: cert, rejectRcpt: true}
	port := server.start(t)
	sender, _ := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: port, Security: SMTPNone, SenderEmail: "no-reply@example.com"})
	err := sender.Send(context.Background(), testMessage())
	var refusal *SMTPError
	if !errors.As(err, &refusal) || refusal.Code != 550 || refusal.Stage != "rcpt to" {
		t.Fatalf("Send error = %v", err)
	}
	if strings.Contains(err.Error(), "ann@example.com") {
		t.Errorf("error %q names the recipient", err)
	}
}

func TestNewSMTPChecksSettings(t *testing.T) {
	base := SMTPConfig{Host: "smtp.example.com", Port: 587, Security: SMTPStartTLS, SenderEmail: "a@example.com"}
	cases := map[string]func(*SMTPConfig){
		"no host":          func(c *SMTPConfig) { c.Host = " " },
		"bad port":         func(c *SMTPConfig) { c.Port = 70000 },
		"unknown security": func(c *SMTPConfig) { c.Security = "ssl" },
		"login in clear":   func(c *SMTPConfig) { c.Security = SMTPNone; c.Username = "u" },
		"no sender":        func(c *SMTPConfig) { c.SenderEmail = "" },
	}
	for name, mutate := range cases {
		cfg := base
		mutate(&cfg)
		if _, err := NewSMTP(cfg); err == nil {
			t.Errorf("%s: NewSMTP accepted %+v", name, cfg)
		}
	}
	if _, err := NewSMTP(base); err != nil {
		t.Errorf("NewSMTP(valid) = %v", err)
	}
}

func TestSMTPRefusesHeaderInjection(t *testing.T) {
	sender, _ := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: 1, Security: SMTPNone, SenderEmail: "a@example.com"})
	msg := testMessage()
	msg.Subject = "hi\r\nBcc: x@example.com"
	if err := sender.Send(context.Background(), msg); err == nil {
		t.Fatal("a subject with a line break was sent")
	}
}
