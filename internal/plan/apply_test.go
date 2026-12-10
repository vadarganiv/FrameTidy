package plan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadSavedPlan(t *testing.T) {
	for _, value := range []string{`{"entries":[]}`, "\xef\xbb\xbf" + `{"entries":[]}`} {
		p, err := ReadPlan(strings.NewReader(value))
		if err != nil || p.Entries == nil || len(p.Entries) != 0 {
			t.Fatalf("read empty saved plan: %+v, %v", p, err)
		}
	}
	for _, value := range []string{`{}`, `{"entries":null}`, `{"entries":[]}{}</ignored>`, `{"entries":[`} {
		if _, err := ReadPlan(strings.NewReader(value)); err == nil {
			t.Errorf("read invalid saved plan %q", value)
		}
	}
}

func TestApplyVerifiesContentAndResumes(t *testing.T) {
	p := newCopyPlan(t)
	payload := strings.Repeat("abcdefgh", 32*1024)
	staged := addPlannedCopy(t, &p, "Клип 1.MOV", "2026/12/vertical/Клип 1.MOV", payload)
	same := addPlannedCopy(t, &p, "Фото.JPG", "unknown-date/photos/Фото.JPG", "JPEG bytes")
	wrong := addPlannedCopy(t, &p, "Клип 2.MP4", "unknown-date/horizontal/Клип 2.MP4", payload)
	writeFixture(t, same.Destination, "JPEG bytes")
	writeFixture(t, wrong.Destination, payload[:len(payload)-1]+"!")
	leftover := filepath.Join(filepath.Dir(staged.Destination), ".frametidy-interrupted.tmp")
	writeFixture(t, leftover, payload[:47])
	beforeSource := snapshot(t, p.Source)
	beforeSame, err := os.Stat(same.Destination)
	if err != nil {
		t.Fatal(err)
	}
	beforeWrong, err := os.Stat(wrong.Destination)
	if err != nil {
		t.Fatal(err)
	}

	results := checkApply(t, p, ApplySummary{Copied: 1, Verified: 1, Conflicts: 1})
	if len(results) != 3 || results[2].Status != StatusConflict || !strings.Contains(results[2].Detail, "different content") {
		t.Errorf("same-size content mismatch did not conflict: %+v", results)
	}
	got, err := os.ReadFile(staged.Destination)
	if err != nil || string(got) != payload {
		t.Fatalf("recovered copy differs: length %d, error %v", len(got), err)
	}
	checkApply(t, p, ApplySummary{Verified: 2, Conflicts: 1})

	for _, check := range []struct {
		path, want string
		before     os.FileInfo
	}{
		{same.Destination, "JPEG bytes", beforeSame},
		{wrong.Destination, payload[:len(payload)-1] + "!", beforeWrong},
		{leftover, payload[:47], nil},
	} {
		data, err := os.ReadFile(check.path)
		if err != nil || string(data) != check.want {
			t.Errorf("existing file %q changed: %v", check.path, err)
		}
		if check.before != nil {
			info, err := os.Stat(check.path)
			if err != nil || !os.SameFile(check.before, info) || !info.ModTime().Equal(check.before.ModTime()) {
				t.Errorf("existing file %q was rewritten: %v", check.path, err)
			}
		}
	}
	if !reflect.DeepEqual(beforeSource, snapshot(t, p.Source)) {
		t.Error("source changed")
	}
	temps, err := filepath.Glob(filepath.Join(filepath.Dir(staged.Destination), ".frametidy-*.tmp"))
	if err != nil || !reflect.DeepEqual(temps, []string{leftover}) {
		t.Errorf("unexpected temporary files %v, error %v", temps, err)
	}
}

func TestApplyReportsConflictsAndContinues(t *testing.T) {
	p := newCopyPlan(t)
	duplicate := addPlannedCopy(t, &p, "a.mp4", "horizontal/clip.mp4", "a")
	addPlannedCopy(t, &p, "b.mp4", "horizontal/clip.mp4", "b")
	missing := addPlannedCopy(t, &p, "missing.mp4", "missing.mp4", "c")
	if err := os.Remove(missing.Source); err != nil {
		t.Fatal(err)
	}
	review := addPlannedCopy(t, &p, "damaged.mp4", "unknown-date/review/damaged.mp4", "broken video contents")
	p.Entries[3].Category, p.Entries[3].Error = "review", "ffprobe failed"
	checkApply(t, p, ApplySummary{Copied: 1, Conflicts: 2, Errors: 1})
	if _, err := os.Stat(duplicate.Destination); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("duplicate path should remain absent: %v", err)
	}
	if data, err := os.ReadFile(review.Destination); err != nil || string(data) != "broken video contents" {
		t.Errorf("readable review entry was not copied: %q, %v", data, err)
	}
}

func TestApplyValidatesEveryPathBeforeCopying(t *testing.T) {
	for _, field := range []string{"source", "destination"} {
		t.Run(field, func(t *testing.T) {
			p := newCopyPlan(t)
			addPlannedCopy(t, &p, "a.mp4", "horizontal/a.mp4", "a")
			addPlannedCopy(t, &p, "b.mp4", "horizontal/b.mp4", "b")
			if field == "source" {
				p.Entries[1].Source = filepath.Join(filepath.Dir(p.Source), "outside.mp4")
			} else {
				p.Entries[1].Destination = filepath.Join(filepath.Dir(p.Destination), "outside.mp4")
			}
			if _, err := Apply(context.Background(), p, nil); err == nil {
				t.Fatal("apply accepted an entry outside the declared root")
			}
			if _, err := os.Stat(p.Destination); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("apply wrote before validating all entries: %v", err)
			}
		})
	}
}

func TestCanceledCopyRemovesItsTemporaryFile(t *testing.T) {
	p := newCopyPlan(t)
	entry := addPlannedCopy(t, &p, "clip.mp4", "clip.mp4", strings.Repeat("clip", 16384))
	if err := os.Mkdir(p.Destination, 0700); err != nil {
		t.Fatal(err)
	}
	source, info, err := readRegularFile(entry.Source)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if copied, err := copyAndPublish(ctx, source, info, entry.Destination); copied || !errors.Is(err, context.Canceled) {
		t.Errorf("copy on canceled context = %v, %v", copied, err)
	}
	if files, err := os.ReadDir(p.Destination); err != nil || len(files) != 0 {
		t.Errorf("canceled copy left files: %v, %v", files, err)
	}
	checkApply(t, p, ApplySummary{Copied: 1})
}

func TestPublishLeavesAnOccupiedDestinationAlone(t *testing.T) {
	dir := t.TempDir()
	staged, dest := filepath.Join(dir, "stage.tmp"), filepath.Join(dir, "clip.mp4")
	writeFixture(t, staged, "verified")
	writeFixture(t, dest, "original")
	if consumed, err := publishWithoutReplacement(staged, dest); consumed || err == nil {
		t.Errorf("publication should fail on an occupied path: %v, %v", consumed, err)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "original" {
		t.Errorf("publication changed an occupied path: %q, %v", got, err)
	}
}

func TestConcurrentApplyToSameDestination(t *testing.T) {
	for _, scenario := range []string{"identical", "different content"} {
		t.Run(scenario, func(t *testing.T) {
			p := newCopyPlan(t)
			data := strings.Repeat("one ", 256*1024)
			entry := addPlannedCopy(t, &p, "source-a.mp4", "category/clip.mp4", data)
			q := p
			other := data
			if scenario == "different content" {
				q.Entries = nil
				other = strings.Repeat("two ", 256*1024)
				addPlannedCopy(t, &q, "source-b.mp4", "category/clip.mp4", other)
			}

			type outcome struct {
				summary ApplySummary
				err     error
				results []ApplyResult
			}
			start, done := make(chan struct{}), make(chan outcome, 2)
			for _, saved := range []Plan{p, q} {
				go func() {
					<-start
					var results []ApplyResult
					summary, err := Apply(context.Background(), saved, func(result ApplyResult) {
						results = append(results, result)
					})
					done <- outcome{summary, err, results}
				}()
			}
			close(start)
			var total ApplySummary
			for range 2 {
				result := <-done
				if result.err != nil || result.summary.Errors != 0 {
					t.Errorf("concurrent apply failed: %+v, %v, results %+v", result.summary, result.err, result.results)
				}
				total.Copied += result.summary.Copied
				total.Verified += result.summary.Verified
				total.Conflicts += result.summary.Conflicts
			}
			want := ApplySummary{Copied: 1, Verified: 1}
			if scenario == "different content" {
				want = ApplySummary{Copied: 1, Conflicts: 1}
			}
			if total != want {
				t.Errorf("concurrent summary = %+v, want %+v", total, want)
			}
			got, err := os.ReadFile(entry.Destination)
			if err != nil || (string(got) != data && string(got) != other) {
				t.Errorf("published file not equal to either source: length %d, error %v", len(got), err)
			}
			files, err := os.ReadDir(filepath.Dir(entry.Destination))
			if err != nil || len(files) != 1 {
				t.Errorf("concurrent apply left temporary files: %v, %v", files, err)
			}
		})
	}
}

func newCopyPlan(t *testing.T) Plan {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return Plan{Source: filepath.Join(dir, "Вход"), Destination: filepath.Join(dir, "Назначение")}
}

func addPlannedCopy(t *testing.T, p *Plan, source, destination, data string) Entry {
	t.Helper()
	entry := Entry{Source: filepath.Join(p.Source, filepath.FromSlash(source)),
		Destination: filepath.Join(p.Destination, filepath.FromSlash(destination))}
	writeFixture(t, entry.Source, data)
	p.Entries = append(p.Entries, entry)
	return entry
}

func checkApply(t *testing.T, p Plan, want ApplySummary) []ApplyResult {
	t.Helper()
	var results []ApplyResult
	got, err := Apply(context.Background(), p, func(result ApplyResult) {
		results = append(results, result)
	})
	if err != nil || got != want {
		t.Fatalf("apply summary = %+v, want %+v, error %v. Results %+v", got, want, err, results)
	}
	return results
}
