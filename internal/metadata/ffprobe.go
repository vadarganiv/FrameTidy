package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// FFmpeg log prefixes contain process-specific addresses. Keep the component
// name and message so an identical failure has identical plan output.
var probeLogAddress = regexp.MustCompile(`(?m)^(\[[^\]\r\n]+) @ (?:0x)?[[:xdigit:]]+\]`)

const (
	probeTimeout = 15 * time.Second
	// Limit demuxing to local media containers. File types such as playlists
	// and concat scripts can reference files other than the input.
	probeFormats = "mov,mp4,m4a,3gp,3g2,mj2,avi,matroska,webm,mpegts,mpeg,asf,flv,mxf"
	dateTags     = "com.apple.quicktime.creationdate,date_recorded,creation_time"
	probeEntries = "stream=index,codec_type,width,height,sample_aspect_ratio" +
		":stream_disposition=default,attached_pic,timed_thumbnails" +
		":stream_side_data=side_data_type,rotation:stream_tags=rotate," + dateTags +
		":format_tags=" + dateTags
)

func findFFprobe(explicit string) (string, error) {
	name := "ffprobe"
	if runtime.GOOS == "windows" {
		name = "ffprobe.exe"
	}
	if explicit != "" {
		path, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe") {
			return "", errors.New("--ffprobe must point to an .exe file on Windows")
		}
		path, err = exec.LookPath(path)
		if err != nil {
			return "", fmt.Errorf("cannot use --ffprobe: %w", err)
		}
		return path, nil
	}

	if executable, err := os.Executable(); err == nil {
		besideExecutable := filepath.Join(filepath.Dir(executable), name)
		if path, err := exec.LookPath(besideExecutable); err == nil {
			return path, nil
		}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", errors.New("ffprobe not found; pass --ffprobe or place it beside FrameTidy or in PATH")
	}
	return filepath.Abs(path)
}

func probeVideo(ctx context.Context, probePath, path string) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, probePath,
		"-v", "error", "-of", "json", "-select_streams", "v",
		"-protocol_whitelist", "file", "-format_whitelist", probeFormats,
		"-show_entries", probeEntries, "-i", path)
	cmd.WaitDelay = time.Second
	output := cappedOutput{limit: 1 << 20}
	diagnostic := cappedOutput{limit: 4 << 10}
	cmd.Stdout, cmd.Stderr = &output, &diagnostic
	if err := cmd.Run(); err != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return Info{}, fmt.Errorf("ffprobe timed out after %s", probeTimeout)
		case ctx.Err() != nil:
			return Info{}, ctx.Err()
		}
		detail := cleanDiagnostic(diagnostic.buffer.String())
		if diagnostic.truncated {
			detail += " ..."
		}
		if detail != "" {
			return Info{}, fmt.Errorf("ffprobe failed: %w (%s)", err, detail)
		}
		return Info{}, fmt.Errorf("ffprobe failed: %w", err)
	}
	if output.truncated {
		return Info{}, errors.New("ffprobe metadata exceeds 1 MiB")
	}
	return parseProbe(output.buffer.Bytes())
}

func cleanDiagnostic(message string) string {
	return strings.TrimSpace(probeLogAddress.ReplaceAllString(message, "$1]"))
}

type cappedOutput struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (o *cappedOutput) Write(p []byte) (int, error) {
	size := len(p)
	if remaining := o.limit - o.buffer.Len(); size > remaining {
		p = p[:remaining]
		o.truncated = true
	}
	o.buffer.Write(p)
	return size, nil
}

type probeStream struct {
	Index       int               `json:"index"`
	CodecType   string            `json:"codec_type"`
	Width       int32             `json:"width"`
	Height      int32             `json:"height"`
	Aspect      string            `json:"sample_aspect_ratio"`
	Tags        map[string]string `json:"tags"`
	Disposition struct {
		Default         int `json:"default"`
		AttachedPicture int `json:"attached_pic"`
		TimedThumbnails int `json:"timed_thumbnails"`
	} `json:"disposition"`
	SideData []struct {
		Type     string   `json:"side_data_type"`
		Rotation *float64 `json:"rotation"`
	} `json:"side_data_list"`
}

func parseProbe(data []byte) (Info, error) {
	var response struct {
		Streams []probeStream `json:"streams"`
		Format  struct {
			Tags map[string]string `json:"tags"`
		} `json:"format"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return Info{}, fmt.Errorf("invalid ffprobe JSON: %w", err)
	}
	primary := mainVideoStream(response.Streams)
	info := Info{Date: probeDate(response.Format.Tags, primary)}
	if primary == nil {
		return info, errors.New("no video stream apart from cover art or thumbnails")
	}
	angle, err := probeRotation(primary)
	info.Frame = VideoFrame{
		Width: primary.Width, Height: primary.Height,
		SampleAspect: primary.Aspect, Rotation: angle,
	}
	return info, err
}

func mainVideoStream(streams []probeStream) *probeStream {
	var primary *probeStream
	for i := range streams {
		stream := &streams[i]
		disposition := stream.Disposition
		if stream.CodecType != "video" || disposition.AttachedPicture != 0 || disposition.TimedThumbnails != 0 {
			continue
		}
		if primary == nil ||
			disposition.Default > primary.Disposition.Default ||
			(disposition.Default == primary.Disposition.Default && stream.Index < primary.Index) {
			primary = stream
		}
	}
	return primary
}

func probeRotation(stream *probeStream) (float64, error) {
	var angles []float64
	for _, side := range stream.SideData {
		if side.Type != "Display Matrix" {
			continue
		}
		if side.Rotation == nil {
			return 0, errors.New("invalid display matrix rotation")
		}
		angles = append(angles, *side.Rotation)
	}
	if raw, ok := lookupTag(stream.Tags, "rotate"); ok {
		angle, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || math.IsNaN(angle) || math.IsInf(angle, 0) {
			return 0, fmt.Errorf("invalid rotate tag %q", raw)
		}
		// The legacy rotate tag uses clockwise angles, while display matrix
		// rotation in ffprobe is counterclockwise.
		angles = append(angles, -angle)
	}
	if len(angles) == 0 {
		return 0, nil
	}
	angle := math.Remainder(angles[0], 360)
	for _, other := range angles[1:] {
		difference := math.Remainder(angle-math.Remainder(other, 360), 360)
		if math.Abs(difference) > 0.0001 {
			return 0, errors.New("conflicting rotation metadata")
		}
	}
	return angle, nil
}

func probeDate(formatTags map[string]string, primary *probeStream) Date {
	var streamTags map[string]string
	if primary != nil {
		streamTags = primary.Tags
	}
	for _, candidate := range []struct {
		tags        map[string]string
		scope, name string
	}{
		{formatTags, "format", "com.apple.quicktime.creationdate"},
		{streamTags, "stream", "com.apple.quicktime.creationdate"},
		{formatTags, "format", "date_recorded"},
		{streamTags, "stream", "date_recorded"},
		{streamTags, "stream", "creation_time"},
		{formatTags, "format", "creation_time"},
	} {
		raw, ok := lookupTag(candidate.tags, candidate.name)
		if !ok {
			continue
		}
		date := parseVideoDate(raw)
		if date.IsZero() || (candidate.name == "creation_time" && date.Equal(quickTimeEpoch)) {
			continue
		}
		return Date{Time: date, Source: candidate.scope + ".tags." + candidate.name}
	}
	return Date{}
}

var quickTimeEpoch = time.Date(1904, time.January, 1, 0, 0, 0, 0, time.UTC)

func parseVideoDate(value string) time.Time {
	value = strings.TrimSpace(value)
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05Z0700",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05Z0700",
		"2006-01-02T15:04:05",
		time.DateTime,
		time.DateOnly,
	} {
		if t, err := time.Parse(layout, value); err == nil && t.Year() >= 1 {
			return t
		}
	}
	return time.Time{}
}

func lookupTag(tags map[string]string, name string) (string, bool) {
	if value, ok := tags[name]; ok {
		return value, true
	}
	// Prefer the exact spelling, then a stable choice among case variants.
	var match string
	for key := range tags {
		if strings.EqualFold(key, name) && (match == "" || key < match) {
			match = key
		}
	}
	value, ok := tags[match]
	return value, ok && match != ""
}
