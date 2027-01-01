package runtime

import (
	"slices"
	"strings"
	"testing"
)

func TestVideoModelProfile(t *testing.T) {
	for model, want := range map[string]bool{
		"wan2.7-t2v": true, "wan2.7-t2v-2026-06-12": true, "wan2.7-i2v-2026-04-25": true, "wan2.7-r2v": true,
		"wan3.0-video": true, "wan3.0-video-prime": true, "happywan": true, "happywan-prime": true, "wan3.0-image": false, "happyhorse-1.1-t2v": false,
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
		{"silent", VideoRequest{Model: "wan2.7-t2v", Prompt: "p", Silent: true}, "audio"},

		{"all-in-one text", VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", Resolution: "480p", Ratio: "adaptive", Duration: 30, Silent: true}, ""},
		{"all-in-one auto duration", VideoRequest{Model: "happywan", Prompt: "p", Ratio: "21:9", Duration: VideoDurationAuto}, ""},
		{"auto duration does not skip later checks", VideoRequest{Model: "happywan", Prompt: "p", Duration: VideoDurationAuto, FirstFrame: image, ReferenceImages: []string{image}}, "combined"},
		{"wan too long", VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", Duration: 31}, "duration"},
		{"happywan longest", VideoRequest{Model: "happywan", Prompt: "p", Duration: 45}, ""},
		{"happywan too long", VideoRequest{Model: "happywan", Prompt: "p", Duration: 46}, "duration"},
		{"4k", VideoRequest{Model: "happywan-prime", Prompt: "p", Resolution: "4k"}, "resolution"},
		{"both frames", VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", FirstFrame: image, LastFrame: image}, ""},
		{"wan last frame alone", VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", LastFrame: image}, "first_frame is required"},
		{"happywan last frame alone", VideoRequest{Model: "happywan", Prompt: "p", LastFrame: image}, ""},
		{"frame with audio", VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", FirstFrame: image, ReferenceAudios: []string{link}}, "combined"},
		{"every kind of reference", VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", ReferenceImages: slices.Repeat([]string{image}, 10), ReferenceVideos: slices.Repeat([]string{link}, 5), ReferenceAudios: slices.Repeat([]string{link}, 5)}, ""},
		{"only audio", VideoRequest{Model: "happywan", Prompt: "p", ReferenceAudios: []string{link}}, ""},
		{"too many images", VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", ReferenceImages: slices.Repeat([]string{image}, 11)}, "10 reference images"},
		{"too many videos", VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", ReferenceVideos: slices.Repeat([]string{link}, 6)}, "5 reference videos"},
		{"no room for the reference video", VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", ReferenceVideos: []string{link}, Duration: 30}, "duration"},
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
