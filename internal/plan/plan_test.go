package plan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"frametidy/internal/metadata"
)

type readMetadata func(context.Context, string, metadata.Kind) (metadata.Info, error)

func (f readMetadata) Read(ctx context.Context, path string, kind metadata.Kind) (metadata.Info, error) {
	return f(ctx, path, kind)
}

func TestBuildStableReadOnlyPlan(t *testing.T) {
	dir := t.TempDir()
	source, destination := filepath.Join(dir, "Вход с пробелом"), filepath.Join(dir, "Назначение")
	for _, name := range []string{"A/Клип.MOV", "B/Клип.MOV", "broken.mp4", "photo.JPG", "square.AVI", "skip.png"} {
		writeFixture(t, filepath.Join(source, filepath.FromSlash(name)), name)
	}
	before := snapshot(t, source)
	timestamp := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	reader := readMetadata(func(_ context.Context, path string, kind metadata.Kind) (metadata.Info, error) {
		switch filepath.Base(path) {
		case "Клип.MOV":
			return metadata.Info{
				Frame: metadata.VideoFrame{Width: 1920, Height: 1080, Rotation: 90},
				Date:  metadata.Date{Time: timestamp, Source: "format.tags.com.apple.quicktime.creationdate"},
			}, nil
		case "square.AVI":
			return metadata.Info{Frame: metadata.VideoFrame{Width: 512, Height: 512}}, nil
		case "photo.JPG":
			return metadata.Info{Date: metadata.Date{Time: timestamp, Source: "exif.DateTimeOriginal"}}, nil
		default:
			return metadata.Info{}, errors.New("unreadable video")
		}
	})
	options := Options{Source: source, Destination: destination}
	first, _, err := Build(context.Background(), options, reader)
	if err != nil {
		t.Fatal(err)
	}
	options.Measure = true
	second, timings, err := Build(context.Background(), options, reader)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) || timings.Elapsed <= 0 {
		t.Errorf("plan should be stable between runs with or without timing")
	}
	if want := (Summary{Files: 5, Review: 1, Errors: 1, UnknownDates: 2, Conflicts: 2}); first.Summary != want {
		t.Fatalf("summary = %+v, want %+v", first.Summary, want)
	}
	wantPaths := []string{
		filepath.Join(destination, "2026", "12", "vertical", "Клип.MOV"),
		filepath.Join(destination, "2026", "12", "vertical", "Клип.MOV"),
		filepath.Join(destination, "unknown-date", "review", "broken.mp4"),
		filepath.Join(destination, "2026", "12", "photos", "photo.JPG"),
		filepath.Join(destination, "unknown-date", "square", "square.AVI"),
	}
	for i, entry := range first.Entries {
		if entry.Destination != wantPaths[i] {
			t.Errorf("entry %d = %q, want %q", i, entry.Destination, wantPaths[i])
		}
	}
	if first.Entries[2].Error == "" || first.Entries[4].Reason == "" || first.Entries[4].DateSource != "unknown" {
		t.Errorf("plan is missing the broken file error or the unknown date reason: %+v", first.Entries)
	}
	if after := snapshot(t, source); !reflect.DeepEqual(before, after) {
		t.Errorf("source changed: got %v, want %v", after, before)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("destination should be absent, got %v", err)
	}
}

func TestExistingDestinationAndBlockedParent(t *testing.T) {
	dir := t.TempDir()
	source, destination := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	writeFixture(t, filepath.Join(source, "photo.jpg"), "JPEG")
	writeFixture(t, filepath.Join(source, "video.mp4"), "MP4")
	writeFixture(t, filepath.Join(destination, "unknown-date", "photos"), "blocking parent")
	writeFixture(t, filepath.Join(destination, "unknown-date", "horizontal", "video.mp4"), "MP4")
	before := snapshot(t, destination)

	p, _, err := Build(context.Background(), Options{Source: source, Destination: destination}, horizontalReader)
	if err != nil {
		t.Fatal(err)
	}
	if p.Summary.Conflicts != 2 || len(p.Entries) != 2 ||
		!strings.Contains(strings.Join(p.Entries[0].Conflicts, " "), "file or link") ||
		!slices.Contains(p.Entries[1].Conflicts, "destination already exists") {
		t.Errorf("unexpected conflict plan %+v", p)
	}
	if after := snapshot(t, destination); !reflect.DeepEqual(before, after) {
		t.Errorf("destination changed: got %v, want %v", after, before)
	}
}

func TestDestinationInsideSource(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "unknown-date", "horizontal")
	writeFixture(t, filepath.Join(source, "clip.mp4"), "MP4")
	for _, bad := range []string{source, filepath.Join(source, "new", "subdirectory")} {
		if _, _, err := Build(context.Background(), Options{Source: source, Destination: bad}, horizontalReader); err == nil {
			t.Errorf("accepted destination %q inside source", bad)
		}
	}
	p, _, err := Build(context.Background(), Options{Source: source, Destination: dir}, horizontalReader)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 1 || !slices.Contains(p.Entries[0].Conflicts, "destination is inside the source") {
		t.Errorf("expected per-file source overlap conflict: %+v", p)
	}
}

func TestSourceLinksAndDestinationAliases(t *testing.T) {
	dir := t.TempDir()
	source, other := filepath.Join(dir, "src"), filepath.Join(dir, "other")
	writeFixture(t, filepath.Join(source, "clip.mp4"), "MP4")
	writeFixture(t, filepath.Join(other, "linked.mp4"), "MP4")
	if err := os.Symlink(other, filepath.Join(source, "link")); err != nil {
		t.Skipf("cannot create directory symlink: %v", err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(source, alias); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{alias, filepath.Join(alias, "new", "subdirectory")} {
		if _, _, err := Build(context.Background(), Options{Source: source, Destination: bad}, horizontalReader); err == nil {
			t.Errorf("accepted a destination aliased to source: %q", bad)
		}
	}
	destination := filepath.Join(dir, "dst")
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(source, filepath.Join(destination, "unknown-date")); err != nil {
		t.Fatal(err)
	}
	p, _, err := Build(context.Background(), Options{Source: source, Destination: destination}, horizontalReader)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 1 || !strings.Contains(strings.Join(p.Entries[0].Conflicts, " "), "file or link") {
		t.Errorf("expected source link to be skipped and destination link flagged: %+v", p)
	}
}

func TestWindowsCaseInsensitiveConflicts(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires Windows path semantics")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "src")
	writeFixture(t, filepath.Join(source, "a", "CLIP.MP4"), "MP4")
	writeFixture(t, filepath.Join(source, "b", "clip.mp4"), "MP4")
	p, _, err := Build(context.Background(), Options{Source: source, Destination: filepath.Join(dir, "dst")}, horizontalReader)
	if err != nil {
		t.Fatal(err)
	}
	if p.Summary.Conflicts != 2 {
		t.Errorf("expected case variants to conflict: %+v", p)
	}
}

var horizontalReader = readMetadata(func(context.Context, string, metadata.Kind) (metadata.Info, error) {
	return metadata.Info{Frame: metadata.VideoFrame{Width: 1920, Height: 1080}}, nil
})

func writeFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			tree[path] = "directory"
			return nil
		}
		data, err := os.ReadFile(path)
		tree[path] = "file:" + string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}
