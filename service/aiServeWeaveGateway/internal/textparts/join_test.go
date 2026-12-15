package textparts

import (
	"strings"
	"testing"
)

func TestJoin(t *testing.T) {
	for _, tc := range []struct {
		name      string
		parts     []string
		want      string
		maxAllocs float64
	}{
		{"empty", nil, "", 0},
		{"skip", []string{"", "image", ""}, "", 0},
		{"one text", []string{"image", "你好", ""}, "你好", 0},
		{"several texts", []string{"你", "", "image", "好", "!"}, "你好!", 1},
		{"many texts", strings.Split(strings.Repeat("x", 256), ""), strings.Repeat("x", 256), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			allocs := testing.AllocsPerRun(100, func() {
				got = Join(tc.parts, func(p *string) string {
					if *p == "image" {
						return ""
					}
					return *p
				})
			})
			if got != tc.want || allocs > tc.maxAllocs {
				t.Errorf("got %q, %.1f allocations, want %q, at most %.1f allocations", got, allocs, tc.want, tc.maxAllocs)
			}
		})
	}
}
