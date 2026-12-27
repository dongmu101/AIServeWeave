package runtime

// OpenAIImageModel reports the Images API models supported by the adapter.
// Do not treat an arbitrary gpt-image prefix as proof of edit support.
func OpenAIImageModel(id string) bool {
	switch id {
	case "gpt-image-1", "gpt-image-1-mini", "gpt-image-1.5", "gpt-image-2":
		return true
	}
	return false
}

// OpenAIStudioOptions is applied after alias resolution, in addition to Valid.
// Studio's normal batch page dispatches one request per output.
func OpenAIStudioOptions(model string, o StudioImageOptions) bool {
	if !OpenAIImageModel(model) || o.Count > 1 || (o.Mode != "mask" && o.Mode != "generate") {
		return false
	}
	if o.Background == "transparent" && model == "gpt-image-2" {
		return false
	}
	switch o.Ratio {
	case "", "auto", "1:1", "3:2", "2:3":
	default:
		return false
	}
	return o.Resolution == "" || o.Resolution == "1K" || model == "gpt-image-2" && o.Resolution == "2K"
}
