package arkvideo

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCreateSendsReferenceMedia(t *testing.T) {
	var got struct {
		Content []struct {
			Type     string            `json:"type"`
			Role     string            `json:"role"`
			ImageURL map[string]string `json:"image_url"`
			VideoURL map[string]string `json:"video_url"`
			AudioURL map[string]string `json:"audio_url"`
		} `json:"content"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cgt-1"}`)
	}))
	defer srv.Close()

	c := New(Config{APIKey: "k", BaseURL: srv.URL, HTTPClient: srv.Client()})
	id, err := c.Create(context.Background(), TaskRequest{
		Model: "seedance", Prompt: "rain",
		Images: []Image{{Role: RoleReferenceImage, URL: "https://example.com/a.png"}},
		Videos: []Media{{Role: RoleReferenceVideo, URL: "asset://asset-1"}},
		Audios: []Media{{Role: RoleReferenceAudio, URL: "https://example.com/a.mp3"}},
	})
	if err != nil || id != "cgt-1" {
		t.Fatalf("Create() = %q, %v", id, err)
	}
	if len(got.Content) != 4 {
		t.Fatalf("content = %+v, want text, image, video and audio", got.Content)
	}
	image, video, audio := got.Content[1], got.Content[2], got.Content[3]
	if image.Type != "image_url" || image.Role != RoleReferenceImage || image.ImageURL["url"] != "https://example.com/a.png" {
		t.Errorf("image item = %+v", image)
	}
	if video.Type != "video_url" || video.Role != RoleReferenceVideo || video.VideoURL["url"] != "asset://asset-1" {
		t.Errorf("video item = %+v", video)
	}
	if audio.Type != "audio_url" || audio.Role != RoleReferenceAudio || audio.AudioURL["url"] != "https://example.com/a.mp3" {
		t.Errorf("audio item = %+v", audio)
	}
}
