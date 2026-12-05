package runtime

import (
	"strings"
	"testing"
)

var (
	testPNG  = append([]byte("\x89PNG\r\n\x1a\n"), "png"...)
	testJPEG = append([]byte("\xff\xd8\xff"), "jpeg"...)
	testGIF  = []byte("GIF89a gif")
	testWebP = []byte("RIFF\x00\x00\x00\x00WEBPVP8 webp")
)

func TestParseImageSize(t *testing.T) {
	for _, tc := range []struct {
		size  string
		w, h  int
		ok    bool
		valid bool
	}{
		{"", 0, 0, false, true},
		{"1024x1024", 1024, 1024, true, true},
		{"1536x1024", 1536, 1024, true, true},
		{"1x1", 1, 1, true, true},
		{"16384x16384", 16384, 16384, true, true},
		{"16385x1024", 0, 0, false, false},
		{"1024x16385", 0, 0, false, false},
		{"99999x1", 0, 0, false, false},
		{"100000x1", 0, 0, false, false},
		{"0x1024", 0, 0, false, false},
		{"01024x1024", 0, 0, false, false},
		{"+1024x1024", 0, 0, false, false},
		{"-1x1", 0, 0, false, false},
		{"1024X1024", 0, 0, false, false},
		{"1024 x 1024", 0, 0, false, false},
		{"1024x", 0, 0, false, false},
		{"x1024", 0, 0, false, false},
		{"1024", 0, 0, false, false},
		{"1x2x3", 0, 0, false, false},
		{"auto", 0, 0, false, false},
		{"１０２４x1024", 0, 0, false, false},
	} {
		w, h, ok := ParseImageSize(tc.size)
		if ok != tc.ok || (ok && (w != tc.w || h != tc.h)) {
			t.Errorf("ParseImageSize(%q)=%d,%d,%v, want %d,%d,%v", tc.size, w, h, ok, tc.w, tc.h, tc.ok)
		}
		if got := ValidImageSize(tc.size); got != tc.valid {
			t.Errorf("ValidImageSize(%q)=%v, want %v", tc.size, got, tc.valid)
		}
	}
}

func TestImageInputType(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"png", testPNG, "image/png"}, {"jpeg", testJPEG, "image/jpeg"}, {"gif", testGIF, "image/gif"}, {"webp", testWebP, "image/webp"},
		{"empty", nil, ""}, {"bmp", []byte("BM bitmap"), ""}, {"text", []byte("hello"), ""}, {"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), ""},
	} {
		if got := ImageInputType(tc.data); got != tc.want {
			t.Errorf("%s: ImageInputType=%q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestValidImageInputs(t *testing.T) {
	png := ImageInput{ContentType: "image/png", Data: testPNG}
	repeat := func(n int) []ImageInput {
		out := make([]ImageInput, n)
		for i := range out {
			out[i] = png
		}
		return out
	}
	exact := append(append([]byte{}, testPNG...), make([]byte, MaxImageInputBytes-len(testPNG))...)
	for _, tc := range []struct {
		name   string
		images []ImageInput
		want   bool
	}{
		{"none", nil, true},
		{"one of each format", []ImageInput{png, {ContentType: "image/jpeg", Data: testJPEG}, {ContentType: "image/gif", Data: testGIF}, {ContentType: "image/webp", Data: testWebP}}, true},
		{"at the count limit", repeat(MaxImageInputs), true},
		{"over the count limit", repeat(MaxImageInputs + 1), false},
		{"at the byte limit", []ImageInput{{ContentType: "image/png", Data: exact}}, true},
		{"over the byte limit together", []ImageInput{{ContentType: "image/png", Data: exact}, png}, false},
		{"empty data", []ImageInput{{ContentType: "image/png"}}, false},
		{"missing content type", []ImageInput{{Data: testPNG}}, false},
		{"mislabelled", []ImageInput{{ContentType: "image/jpeg", Data: testPNG}}, false},
		{"parameterised content type", []ImageInput{{ContentType: "image/png; charset=binary", Data: testPNG}}, false},
		{"unsupported format", []ImageInput{{ContentType: "image/bmp", Data: []byte("BM bitmap")}}, false},
	} {
		if got := ValidImageInputs(tc.images); got != tc.want {
			t.Errorf("%s: ValidImageInputs=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestImageSizeHint(t *testing.T) {
	for _, tc := range []struct{ size, want string }{
		{"", ""},
		{"auto", ""},
		{"0x10", ""},
		{"1024x1024", "Output size: a square image with aspect ratio 1:1, 1024x1024 pixels or as close to that as possible."},
		{"1536x1024", "Output size: a landscape image with aspect ratio 3:2, 1536x1024 pixels or as close to that as possible."},
		{"1024x1536", "Output size: a portrait image with aspect ratio 2:3, 1024x1536 pixels or as close to that as possible."},
		{"1920x1080", "Output size: a landscape image with aspect ratio 16:9, 1920x1080 pixels or as close to that as possible."},
		{"7x5", "Output size: a landscape image with aspect ratio 7:5, 7x5 pixels or as close to that as possible."},
	} {
		if got := ImageSizeHint(tc.size); got != tc.want {
			t.Errorf("ImageSizeHint(%q)=%q, want %q", tc.size, got, tc.want)
		}
	}
	if strings.Contains(ImageSizeHint("16384x1"), "\n") {
		t.Error("ImageSizeHint contains a newline, want one sentence")
	}
}
