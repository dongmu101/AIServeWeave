package openai

import (
	"testing"

	"AIServeWeave/common/runtime"
)

func TestOpenAIImageSizes(t *testing.T) {
	for _, tc := range []struct {
		w, h int
		want string
	}{
		{0, 0, "auto"}, {3840, 2160, "3840x2160"}, {2304, 4096, "2160x3840"}, {2048, 1152, "2048x1152"},
	} {
		if got := imageSize("gpt-image-2", tc.w, tc.h); got != tc.want {
			t.Errorf("%dx%d: %s", tc.w, tc.h, got)
		}
	}
	for _, w := range []int{1, 333, 600, 1024, 1344, 2048, 3840, 4096, 16384} {
		for _, h := range []int{1, 384, 623, 1024, 1344, 2345, 3840, 16384} {
			size := imageSize("gpt-image-2", w, h)
			x, y, ok := runtime.ParseImageSize(size)
			if !ok || max(x, y) > 3840 || max(x, y) > 3*min(x, y) || x%16 != 0 || y%16 != 0 || x*y < 655360 || x*y > 8294400 {
				t.Fatalf("%dx%d: %s", w, h, size)
			}
		}
	}
}
