package mailer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrevoSendsTheDocumentedRequest(t *testing.T) {
	var got brevoRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v3/smtp/email" {
			t.Errorf("request = %s %s, want POST /v3/smtp/email", r.Method, r.URL.Path)
		}
		if r.Header.Get("api-key") != "xkeysib-test" {
			t.Errorf("api-key header = %q", r.Header.Get("api-key"))
		}
		if r.Header.Get("content-type") != "application/json" {
			t.Errorf("content-type = %q", r.Header.Get("content-type"))
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("decoding body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"messageId":"<1@relay>"}`))
	}))
	defer server.Close()

	sender, err := NewBrevo(BrevoConfig{APIKey: "xkeysib-test", SenderEmail: "no-reply@example.com", SenderName: "AISW", BaseURL: server.URL + "/"})
	if err != nil {
		t.Fatalf("NewBrevo: %v", err)
	}
	err = sender.Send(context.Background(), Message{To: "ann@example.com", Subject: "Hi", HTML: "<p>1</p>", Text: "1", Tags: []string{"signup-code"}})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if got.Sender != (brevoAddress{Email: "no-reply@example.com", Name: "AISW"}) {
		t.Errorf("sender = %+v", got.Sender)
	}
	if len(got.To) != 1 || got.To[0].Email != "ann@example.com" {
		t.Errorf("to = %+v", got.To)
	}
	if got.Subject != "Hi" || got.HTMLContent != "<p>1</p>" || got.TextContent != "1" {
		t.Errorf("content = %+v", got)
	}
	if len(got.Tags) != 1 || got.Tags[0] != "signup-code" {
		t.Errorf("tags = %v", got.Tags)
	}
}

func TestBrevoRefusalKeepsOnlyStatusAndCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"invalid_parameter","message":"email ann@example.com is not valid"}`))
	}))
	defer server.Close()

	sender, err := NewBrevo(BrevoConfig{APIKey: "xkeysib-secret", SenderEmail: "no-reply@example.com", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewBrevo: %v", err)
	}
	err = sender.Send(context.Background(), Message{To: "ann@example.com", Subject: "Hi", Text: "1"})
	var refusal *BrevoError
	if !errors.As(err, &refusal) {
		t.Fatalf("Send error = %v, want *BrevoError", err)
	}
	if refusal.Status != http.StatusBadRequest || refusal.Code != "invalid_parameter" {
		t.Errorf("refusal = %+v", refusal)
	}
	for _, leak := range []string{"ann@example.com", "xkeysib-secret"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error %q contains %q", err, leak)
		}
	}
}

func TestBrevoRefusalWithoutJSONBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("nope"))
	}))
	defer server.Close()

	sender, _ := NewBrevo(BrevoConfig{APIKey: "k", SenderEmail: "s@example.com", BaseURL: server.URL})
	err := sender.Send(context.Background(), Message{To: "a@example.com"})
	var refusal *BrevoError
	if !errors.As(err, &refusal) || refusal.Status != http.StatusUnauthorized || refusal.Code != "" {
		t.Fatalf("Send error = %v", err)
	}
}

func TestNewBrevoRefusesMissingSettings(t *testing.T) {
	if _, err := NewBrevo(BrevoConfig{SenderEmail: "s@example.com"}); err == nil {
		t.Error("an empty API key was accepted")
	}
	if _, err := NewBrevo(BrevoConfig{APIKey: "k"}); err == nil {
		t.Error("an empty sender was accepted")
	}
	b, err := NewBrevo(BrevoConfig{APIKey: "k", SenderEmail: "s@example.com"})
	if err != nil || b.url != DefaultBrevoBaseURL+"/v3/smtp/email" {
		t.Fatalf("default URL = %v, %v", b, err)
	}
}
