package runtime

import (
	"slices"
	"strings"
)

const (
	StudioReferenceLimit = 64 << 20
	StudioFileLimit      = 20 << 20
	StudioOutputLimit    = 128 << 20
)

var StudioRatios = []string{"auto", "1:1", "1:4", "1:8", "2:3", "3:2", "3:4", "4:1", "4:3", "4:5", "5:4", "8:1", "9:16", "16:9", "21:9"}

type StudioImageOptions struct {
	Mode       string `json:"mode"`
	Ratio      string `json:"ratio,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	Format     string `json:"format,omitempty"`
	Background string `json:"background,omitempty"`
	Count      int    `json:"count,omitempty"`
}

// Valid enforces the provider mode matrix before a paid submission.
func (o StudioImageOptions) Valid(prompt string, refs int, mask bool) bool {
	if refs > 14 || o.Count < 0 || o.Count > 4 || (o.Resolution == "8K" || o.Mode != "generate") && o.Count > 1 || len(prompt) > MaxImagePromptBytes || mask != (o.Mode == "mask") {
		return false
	}
	text := strings.TrimSpace(prompt) != ""
	if !slices.Contains([]string{"", "png", "jpeg"}, o.Format) || !slices.Contains([]string{"", "1K", "2K", "4K", "8K"}, o.Resolution) {
		return false
	}
	if o.Mode == "generate" {
		return text && (o.Ratio == "" || slices.Contains(StudioRatios, o.Ratio)) && slices.Contains([]string{"", "auto", "transparent", "opaque"}, o.Background) && !(o.Background == "transparent" && o.Format == "jpeg")
	}
	if o.Background != "" || o.Ratio != "" {
		return false
	}
	switch o.Mode {
	case "mask":
		return text && refs > 0 && o.Resolution == "" && o.Format != "jpeg"
	case "layers":
		return text && refs > 0 && o.Format != "jpeg" && (o.Resolution == "" || o.Resolution == "1K" || o.Resolution == "2K")
	case "svg":
		return (text || refs > 0) && o.Format == "" && (o.Resolution == "" || o.Resolution == "1K" || o.Resolution == "2K")
	case "upscale":
		return !text && refs > 0 && o.Resolution != "" && o.Resolution != "1K"
	}
	return false
}
