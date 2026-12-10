package plan

import (
	"testing"
	"time"

	"frametidy/internal/metadata"
)

func TestClassifyVideo(t *testing.T) {
	for _, test := range []struct {
		name          string
		width, height int32
		sar           string
		rotation      float64
		want          string
	}{
		{"regular MP4", 1920, 1080, "1:1", 0, "horizontal"},
		{"quarter turn", 1920, 1080, "1:1", 90, "vertical"},
		{"three quarter turn", 1920, 1080, "1:1", 270, "vertical"},
		{"half turn", 1920, 1080, "1:1", 180, "horizontal"},
		{"square", 1080, 1080, "", -90, "square"},
		{"anamorphic square", 720, 576, "4:5", 0, "square"},
		{"anamorphic portrait", 720, 576, "2:3", 0, "vertical"},
		{"rotated anamorphic portrait", 720, 576, "2:3", 90, "horizontal"},
		{"unspecified SAR", 1080, 1920, "N/A", 0, "vertical"},
		{"zero numerator sentinel", 1920, 1080, "0:1", 0, "horizontal"},
		{"diagonal", 1920, 1080, "", 45, "square"},
		{"invalid width", 0, 1080, "", 0, ""},
		{"invalid SAR", 1920, 1080, "1:0", 0, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := classifyVideo(metadata.VideoFrame{
				Width: test.width, Height: test.height, SampleAspect: test.sar, Rotation: test.rotation,
			})
			if got != test.want || (err != nil) != (test.want == "") {
				t.Errorf("category = %q, error = %v, want %q", got, err, test.want)
			}
		})
	}
}

func TestMedian(t *testing.T) {
	if got := median([]time.Duration{40, 10, 30, 20}); got != 25 {
		t.Errorf("median = %d, want 25", got)
	}
}
