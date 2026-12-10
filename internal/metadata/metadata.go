package metadata

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Kind int

const (
	Unsupported Kind = iota
	Photo
	Video
)

func KindOf(path string) Kind {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return Photo
	case ".mp4", ".m4v", ".mov", ".avi", ".mkv", ".webm", ".3gp", ".3g2",
		".mts", ".m2ts", ".ts", ".mpg", ".mpeg", ".wmv", ".flv", ".mxf":
		return Video
	default:
		return Unsupported
	}
}

type Date struct {
	Time   time.Time
	Source string
}

type VideoFrame struct {
	Width, Height int32
	SampleAspect  string
	Rotation      float64
}

type Info struct {
	Date  Date
	Frame VideoFrame
}

// Reader reads metadata from files without changing them. It is safe for
// concurrent use. A missing probe affects videos only.
type Reader struct {
	probePath string
	probeErr  error
}

func NewReader(probePath string) Reader {
	path, err := findFFprobe(probePath)
	return Reader{probePath: path, probeErr: err}
}

func (r Reader) Read(ctx context.Context, path string, kind Kind) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	switch kind {
	case Photo:
		f, err := os.Open(path)
		if err != nil {
			return Info{}, err
		}
		defer f.Close()
		date, err := readJPEGDate(f)
		if err != nil {
			return Info{Date: date}, fmt.Errorf("read JPEG metadata: %w", err)
		}
		return Info{Date: date}, nil
	case Video:
		if r.probeErr != nil {
			return Info{}, r.probeErr
		}
		return probeVideo(ctx, r.probePath, path)
	default:
		return Info{}, fmt.Errorf("unsupported media extension %q", filepath.Ext(path))
	}
}
