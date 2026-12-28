package runtime

// OpenAIImageModel reports the Images API models supported by the adapter.
// Do not treat an arbitrary gpt-image prefix as proof of edit support.
func OpenAIImageModel(id string) bool {
	switch id {
	case "gpt-image-1", "gpt-image-1-mini", "gpt-image-1.5":
		return true
	}
	return OpenAIImageCustomSize(id)
}

// OpenAIImageCustomSize reports the models that accept any WIDTHxHEIGHT on the
// 16px grid. The API has no bare gpt-image-2.5 or gpt-image-2.6 ID.
func OpenAIImageCustomSize(id string) bool {
	switch id {
	case "gpt-image-2",
		"gpt-image-2.5-flare", "gpt-image-2.5-flare-2026-09-08",
		"gpt-image-2.5-sunburst", "gpt-image-2.5-sunburst-2026-09-08",
		"gpt-image-2.6-flare", "gpt-image-2.6-sunburst":
		return true
	}
	return false
}

// OpenAIImageTransparent reports the models offered with a transparent background.
func OpenAIImageTransparent(id string) bool {
	return OpenAIImageModel(id) && id != "gpt-image-2"
}

// OpenAIStudioOptions is applied after alias resolution, in addition to Valid.
// Studio's normal batch page dispatches one request per output.
func OpenAIStudioOptions(model string, o StudioImageOptions) bool {
	if !OpenAIImageModel(model) || o.Count > 1 || (o.Mode != "mask" && o.Mode != "generate") {
		return false
	}
	if o.Background == "transparent" && !OpenAIImageTransparent(model) {
		return false
	}
	switch o.Ratio {
	case "", "auto", "1:1", "3:2", "2:3":
	default:
		return false
	}
	return o.Resolution == "" || o.Resolution == "1K" || o.Resolution == "2K" && OpenAIImageCustomSize(model)
}
