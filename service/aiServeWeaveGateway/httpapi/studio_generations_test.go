package httpapi

import (
	"encoding/json"
	"slices"
	"strconv"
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

func TestBuildGenerationGivesEveryImageNodeTheReferenceImages(t *testing.T) {
	ref := json.RawMessage(`{"run_id":"r","artifact_id":"a"}`)
	req := studioGenerationRequest{
		Kind:   studioGenerationImage,
		Params: json.RawMessage(`{"model":"codex-image","prompt":"a fox","size":"1536x1024","count":2}`),
		Inputs: map[string]json.RawMessage{"ref_2": ref, "ref_1": ref, "ref_10": ref},
	}
	def, prompt, issues := buildGeneration(req, nil)
	if len(issues) > 0 || prompt != "a fox" {
		t.Fatalf("buildGeneration() = %q, %+v", prompt, issues)
	}
	want := []string{"{{inputs.ref_1}}", "{{inputs.ref_2}}", "{{inputs.ref_10}}"}
	images := 0
	for _, n := range def.Nodes {
		if n.Type != flowdef.NodeImage {
			continue
		}
		images++
		c, err := n.Image()
		if err != nil || c.Model != "codex-image" || c.Size != "1536x1024" || !slices.Equal(c.ReferenceImages, want) {
			t.Fatalf("image node %s config = %+v (%v), want size and references %v", n.ID, c, err, want)
		}
	}
	if images != 2 {
		t.Fatalf("image nodes = %d, want 2", images)
	}
	var names []string
	for _, in := range def.Inputs {
		if in.Type == flowdef.TypeImage {
			names = append(names, in.Name)
		}
	}
	if !slices.Equal(names, []string{"ref_1", "ref_2", "ref_10"}) {
		t.Fatalf("image inputs = %v", names)
	}
}

func TestBuildGenerationLocatesImageReferenceIssues(t *testing.T) {
	inputs := map[string]json.RawMessage{}
	for i := 1; i <= flowdef.MaxImageReferenceImages+1; i++ {
		inputs["ref_"+strconv.Itoa(i)] = json.RawMessage(`{"run_id":"r","artifact_id":"a"}`)
	}
	_, _, issues := buildGeneration(studioGenerationRequest{
		Kind: studioGenerationImage, Params: json.RawMessage(`{"model":"codex-image","prompt":"a fox"}`), Inputs: inputs,
	}, nil)
	if len(issues) != 1 || issues[0].Field != "params.reference_images" {
		t.Fatalf("buildGeneration() issues = %+v, want one on params.reference_images", issues)
	}
}
