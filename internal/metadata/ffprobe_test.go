package metadata

import (
	"strings"
	"testing"
	"time"
)

func TestParseProbeSelectsPrimaryMOVStream(t *testing.T) {
	data := `{
		"streams": [
			{"index": 0, "codec_type": "video", "width": 600, "height": 600,
			 "disposition": {"default": 1, "attached_pic": 1}},
			{"index": 1, "codec_type": "video", "width": 320, "height": 180,
			 "disposition": {"default": 1, "timed_thumbnails": 1}},
			{"index": 2, "codec_type": "video", "width": 640, "height": 360},
			{"index": 8, "codec_type": "video", "width": 3840, "height": 2160,
			 "disposition": {"default": 1}},
			{"index": 3, "codec_type": "video", "width": 1920, "height": 1080,
			 "sample_aspect_ratio": "1:1", "disposition": {"default": 1},
			 "tags": {"rotate": "90", "creation_time": "2025-01-01T00:00:00Z"},
			 "side_data_list": [{"side_data_type": "Display Matrix", "rotation": -90}]}
		],
		"format": {"tags": {"com.apple.quicktime.creationdate": "2026-12-01T00:15:00+0200",
		                    "creation_time": "2025-03-01T00:00:00Z"}}
	}`
	info, err := parseProbe([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	want := VideoFrame{Width: 1920, Height: 1080, SampleAspect: "1:1", Rotation: -90}
	if info.Frame != want {
		t.Errorf("frame = %+v, want %+v", info.Frame, want)
	}
	if got := info.Date.Time.Format(time.DateOnly); got != "2026-12-01" {
		t.Errorf("local calendar date = %s", got)
	}
	if got := info.Date.Source; got != "format.tags.com.apple.quicktime.creationdate" {
		t.Errorf("date source = %q", got)
	}
}

func TestParseProbeDates(t *testing.T) {
	for _, test := range []struct {
		name, streamTags, formatTags, date, source string
	}{
		{"ordinary MP4", `{"creation_time":"2025-05-06T12:34:56.123Z"}`,
			`{"creation_time":"2026-12-01T09:00:00Z"}`, "2025-05-06", "stream.tags.creation_time"},
		{"container fallback", `{"creation_time":"1904-01-01T00:00:00Z"}`,
			`{"creation_time":"2026-12-01T09:00:00Z"}`, "2026-12-01", "format.tags.creation_time"},
		{"recording tag", `{"creation_time":"2026-12-01T09:00:00Z"}`,
			`{"DATE_RECORDED":"2025-07-01"}`, "2025-07-01", "format.tags.date_recorded"},
		{"unknown date", `{"creation_time":"0000-00-00"}`,
			`{"creation_time":"broken","date":"2026-12-01"}`, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := `{"streams":[{"index":0,"codec_type":"video","width":1280,"height":720,"tags":` +
				test.streamTags + `}],"format":{"tags":` + test.formatTags + `}}`
			info, err := parseProbe([]byte(data))
			if err != nil {
				t.Fatal(err)
			}
			var date string
			if !info.Date.Time.IsZero() {
				date = info.Date.Time.Format(time.DateOnly)
			}
			if date != test.date || info.Date.Source != test.source || info.Frame.Rotation != 0 {
				t.Errorf("got %+v, want date %q from %q and rotation 0", info, test.date, test.source)
			}
		})
	}
}

func TestParseProbeErrors(t *testing.T) {
	for _, test := range []struct {
		name, json, errorText string
	}{
		{"malformed JSON", `{"streams": [`, "invalid ffprobe JSON"},
		{"only cover", `{"streams":[{"codec_type":"video","disposition":{"attached_pic":1}}]}`, "no video stream"},
		{"missing angle", `{"streams":[{"codec_type":"video","side_data_list":[{"side_data_type":"Display Matrix"}]}]}`, "invalid display matrix"},
		{"conflicting rotation", `{"streams":[{"codec_type":"video","tags":{"rotate":"0"},
			"side_data_list":[{"side_data_type":"Display Matrix","rotation":90}]}]}`, "conflicting rotation"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseProbe([]byte(test.json))
			if err == nil || !strings.Contains(err.Error(), test.errorText) {
				t.Errorf("error = %v, want %q", err, test.errorText)
			}
		})
	}
}

func TestProbeDiagnosticDoesNotIncludeProcessAddresses(t *testing.T) {
	first := "[mov,mp4 @ 000002a03ab3bf80] moov atom not found\n[in#0 @ 0x98df] invalid data\n"
	second := "[mov,mp4 @ 000001c3bc7cbe80] moov atom not found\n[in#0 @ 0xfde5] invalid data\n"
	want := "[mov,mp4] moov atom not found\n[in#0] invalid data"
	if cleanDiagnostic(first) != want || cleanDiagnostic(second) != want {
		t.Errorf("not a stable diagnostic: %q / %q", cleanDiagnostic(first), cleanDiagnostic(second))
	}
}
