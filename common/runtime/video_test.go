package runtime

import (
	"strings"
	"testing"
)

func TestVideoModelProfile(t *testing.T) {
	for model, want := range map[string]bool{
		"wan2.7-t2v": true, "wan2.7-t2v-2026-06-12": true, "wan2.7-i2v-2026-04-25": true, "wan2.7-r2v": true,
		"wan2.7-t2video": false, "wan2.7-image": false, "qwen-plus": false, "": false,
	} {
		if _, ok := VideoModelProfile(model); ok != want {
			t.Errorf("VideoModelProfile(%q) = %v", model, ok)
		}
	}
}

func TestVideoProfileCheck(t *testing.T) {
	const image, link = "data:image/png;base64,AA==", "https://x.example/a"
	for _, tc := range []struct {
		name    string
		req     VideoRequest
		problem string // "" means accepted / "" 表示接受
	}{
		{"text", VideoRequest{Model: "wan2.7-t2v", Prompt: "p", Resolution: "1080p", Ratio: "3:4", Duration: 15}, ""},
		{"text defaults", VideoRequest{Model: "wan2.7-t2v", Prompt: "p"}, ""},
		{"text without prompt", VideoRequest{Model: "wan2.7-t2v", Prompt: " "}, "prompt"},
		{"resolution", VideoRequest{Model: "wan2.7-t2v", Prompt: "p", Resolution: "480p"}, "resolution"},
		{"ratio", VideoRequest{Model: "wan2.7-t2v", Prompt: "p", Ratio: "21:9"}, "ratio"},
		{"auto duration", VideoRequest{Model: "wan2.7-t2v", Prompt: "p", Duration: -1}, "duration"},
		{"too long", VideoRequest{Model: "wan2.7-t2v", Prompt: "p", Duration: 16}, "duration"},
		{"text with frame", VideoRequest{Model: "wan2.7-t2v", Prompt: "p", FirstFrame: image}, "first_frame"},
		{"text with reference", VideoRequest{Model: "wan2.7-t2v", Prompt: "p", ReferenceImages: []string{image}}, "reference"},
		{"two audios", VideoRequest{Model: "wan2.7-t2v", Prompt: "p", ReferenceAudios: []string{link, link}}, "audio"},
		{"image", VideoRequest{Model: "wan2.7-i2v", FirstFrame: image, LastFrame: image}, ""},
		{"image without frame", VideoRequest{Model: "wan2.7-i2v", Prompt: "p"}, "first_frame"},
		{"image with ratio", VideoRequest{Model: "wan2.7-i2v", FirstFrame: image, Ratio: "16:9"}, "ratio"},
		{"reference", VideoRequest{Model: "wan2.7-r2v", Prompt: "p", ReferenceImages: []string{image}, Duration: 15}, ""},
		{"no reference", VideoRequest{Model: "wan2.7-r2v", Prompt: "p", FirstFrame: image}, "reference"},
		{"six references", VideoRequest{Model: "wan2.7-r2v", Prompt: "p", ReferenceImages: []string{image, image, image, image, image}, ReferenceVideos: []string{link}}, "5"},
		{"reference video too long", VideoRequest{Model: "wan2.7-r2v", Prompt: "p", ReferenceVideos: []string{link}, Duration: 11}, "duration"},
		{"reference with last frame", VideoRequest{Model: "wan2.7-r2v", Prompt: "p", ReferenceImages: []string{image}, LastFrame: image}, "last_frame"},
	} {
		profile, ok := VideoModelProfile(tc.req.Model)
		if !ok {
			t.Fatal(tc.req.Model)
		}
		err := profile.Check(tc.req)
		if tc.problem == "" && err != nil || tc.problem != "" && (err == nil || !strings.Contains(err.Error(), tc.problem)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.problem)
		}
	}
}

func TestVideoMeter(t *testing.T) {
	for resolution, want := range map[string]string{"720p": "video_second.720p", "1080P": "video_second.1080p", "": "video_second", "7 20": "video_second"} {
		if got := VideoMeter(resolution); got != want {
			t.Errorf("VideoMeter(%q) = %q, want %q", resolution, got, want)
		}
	}
}
