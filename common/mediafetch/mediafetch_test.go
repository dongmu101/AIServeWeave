package mediafetch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestCheckURL(t *testing.T) {
	for link, want := range map[string]string{
		"https://a.example.com/x.png?Expires=1&Signature=b%2Bc": "https://a.example.com/x.png?Expires=1&Signature=b%2Bc",
		"http://a.example.com/x.mp4?Expires=1":                  "https://a.example.com/x.mp4?Expires=1",
	} {
		if got, err := CheckURL(link); err != nil || got != want {
			t.Errorf("CheckURL(%q) = %q, %v; want %q", link, got, err, want)
		}
	}
	for _, link := range []string{"", "ftp://a/x", "file:///etc/passwd", "https://u:p@a/x", "http://a:8080/x", "https:///x", "//a/x"} {
		if _, err := CheckURL(link); !errors.Is(err, ErrURL) {
			t.Errorf("CheckURL(%q) = %v, want ErrURL", link, err)
		}
	}
}

func TestAllowedRefusesInternalAddresses(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.1", "169.254.169.254", "100.100.100.200", "::1", "fd00::1", "64:ff9b::a00:1", "0.0.0.0"} {
		if allowed(netip.MustParseAddr(ip)) {
			t.Errorf("%s was allowed", ip)
		}
	}
	if !allowed(netip.MustParseAddr("47.100.1.1")) {
		t.Error("a public address was refused")
	}
}

func TestNewClientRefusesLoopback(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	_, _, _, err := Open(context.Background(), NewClient(), srv.URL+"/?Signature=secret", 0)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpen(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusFound {
			w.Header().Set("Location", "https://elsewhere.example/")
		}
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(status)
		if status == http.StatusOK {
			w.(http.Flusher).Flush() // no Content-Length / 不带 Content-Length
			_, _ = io.WriteString(w, "0123456789")
		}
	}))
	defer srv.Close()
	client := srv.Client()
	client.CheckRedirect = NewClient().CheckRedirect

	body, size, contentType, err := Open(context.Background(), client, srv.URL, 10)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	if string(data) != "0123456789" || err != nil || size != -1 || contentType != "image/png" {
		t.Fatalf("got %q size %d type %q err %v", data, size, contentType, err)
	}
	body, _, _, err = Open(context.Background(), client, srv.URL, 9)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadAll(body); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized body: %v", err)
	}
	for code, want := range map[int]error{403: ErrExpired, 404: ErrExpired, 302: ErrStatus, 500: ErrStatus} {
		status = code
		if _, _, _, err := Open(context.Background(), client, srv.URL, 0); !errors.Is(err, want) {
			t.Errorf("HTTP %d: %v, want %v", code, err, want)
		}
	}
}
