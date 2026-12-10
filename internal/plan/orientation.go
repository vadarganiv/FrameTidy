package plan

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"frametidy/internal/metadata"
)

func classifyVideo(frame metadata.VideoFrame) (string, error) {
	if frame.Width <= 0 || frame.Height <= 0 {
		return "", fmt.Errorf("invalid video dimensions %d x %d", frame.Width, frame.Height)
	}
	width, height := int64(frame.Width), int64(frame.Height)
	sar := strings.TrimSpace(frame.SampleAspect)
	if sar != "" && !strings.EqualFold(sar, "N/A") && sar != "0:1" {
		numerator, denominator, ok := strings.Cut(sar, ":")
		num, numErr := strconv.ParseInt(numerator, 10, 32)
		den, denErr := strconv.ParseInt(denominator, 10, 32)
		if !ok || numErr != nil || denErr != nil || num <= 0 || den <= 0 {
			return "", fmt.Errorf("invalid sample aspect ratio %q", sar)
		}
		// Cross multiplication preserves exact equality for anamorphic video.
		width, height = width*num, height*den
	}
	if math.IsNaN(frame.Rotation) || math.IsInf(frame.Rotation, 0) {
		return "", fmt.Errorf("invalid rotation %v", frame.Rotation)
	}
	// For the bounding rectangle of a rotated frame, W' - H' has the
	// sign of (W - H) * (abs(cos(angle)) - abs(sin(angle))).
	angle := math.Abs(math.Remainder(frame.Rotation, 180))
	if angle == 45 || width == height {
		return "square", nil
	}
	if angle > 45 {
		width, height = height, width
	}
	if width > height {
		return "horizontal", nil
	}
	return "vertical", nil
}
