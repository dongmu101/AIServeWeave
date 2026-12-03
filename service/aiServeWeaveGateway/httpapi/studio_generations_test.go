package httpapi

import (
	"encoding/json"
	"slices"
	"testing"

	"AIServeWeave/common/flowdef"
)

func TestBuildGenerationCarriesReferenceLinks(t *testing.T) {
	req := studioGenerationRequest{Kind: studioGenerationVideo, Params: json.RawMessage(`{"model":"seedance","prompt":"rain",
		"reference_image_urls":["https://example.com/a.png"],
		"reference_video_urls":["asset://asset-20260506174848-zzmc8"],
		"reference_audio_urls":["https://example.com/a.mp3"]}`)}
	def, _, issues := buildGeneration(req, nil)
	if len(issues) > 0 {
		t.Fatalf("buildGeneration() issues = %+v", issues)
	}
	var video flowdef.VideoConfig
	for _, n := range def.Nodes {
		if n.Type == flowdef.NodeVideo {
			video, _ = n.Video()
		}
	}
	if !slices.Equal(video.ReferenceImageURLs, []string{"https://example.com/a.png"}) ||
		!slices.Equal(video.ReferenceVideoURLs, []string{"asset://asset-20260506174848-zzmc8"}) ||
		!slices.Equal(video.ReferenceAudioURLs, []string{"https://example.com/a.mp3"}) {
		t.Fatalf("video config = %+v", video)
	}
}

func TestBuildGenerationLocatesReferenceLinkIssues(t *testing.T) {
	for _, tt := range []struct {
		name, params, field string
	}{
		{"bad video link", `{"model":"seedance","prompt":"rain","reference_video_urls":["https://example.com/a.mp4","file:///etc/passwd"]}`, "params.reference_video_urls"},
		{"bad audio link", `{"model":"seedance","prompt":"rain","reference_audio_urls":["not a link"]}`, "params.reference_audio_urls"},
		{"too many images", `{"model":"seedance","prompt":"rain","reference_image_urls":[` +
			`"https://e.com/1","https://e.com/2","https://e.com/3","https://e.com/4","https://e.com/5","https://e.com/6",` +
			`"https://e.com/7","https://e.com/8","https://e.com/9","https://e.com/10","https://e.com/11"]}`, "params.reference_images"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, _, issues := buildGeneration(studioGenerationRequest{Kind: studioGenerationVideo, Params: json.RawMessage(tt.params)}, nil)
			if len(issues) != 1 || issues[0].Field != tt.field {
				t.Fatalf("buildGeneration() issues = %+v, want one on %s", issues, tt.field)
			}
		})
	}
}
