package plan

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"frametidy/internal/metadata"
)

type MetadataReader interface {
	Read(context.Context, string, metadata.Kind) (metadata.Info, error)
}

type Options struct {
	Source, Destination string
	Measure             bool
}

type Plan struct {
	Source      string  `json:"source"`
	Destination string  `json:"destination"`
	Entries     []Entry `json:"entries"`
	ScanErrors  []Issue `json:"scan_errors,omitempty"`
	Summary     Summary `json:"summary"`
}

type Entry struct {
	Source      string   `json:"source"`
	Destination string   `json:"destination"`
	Category    string   `json:"category"`
	Orientation string   `json:"orientation,omitempty"`
	Date        string   `json:"date,omitempty"`
	DateSource  string   `json:"date_source"`
	Reason      string   `json:"reason,omitempty"`
	Error       string   `json:"error,omitempty"`
	Conflicts   []string `json:"conflicts,omitempty"`
}

type Issue struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

type Summary struct {
	Files        int `json:"files"`
	Errors       int `json:"errors"`
	Review       int `json:"review"`
	UnknownDates int `json:"unknown_dates"`
	Conflicts    int `json:"conflicts"`
}

type Timings struct {
	Elapsed    time.Duration
	MedianFile time.Duration
}

type candidate struct {
	path string
	kind metadata.Kind
}

const (
	readerLimit = 4
	review      = "review"
	unknownDate = "unknown-date"
)

func Build(ctx context.Context, options Options, reader MetadataReader) (Plan, Timings, error) {
	start := time.Now()
	roots, err := resolveRoots(options.Source, options.Destination)
	if err != nil {
		return Plan{}, Timings{}, err
	}
	result := Plan{Source: roots.source, Destination: roots.destination}
	var candidates []candidate
	err = filepath.WalkDir(roots.source, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			result.ScanErrors = append(result.ScanErrors, Issue{Path: path, Error: walkErr.Error()})
			return nil
		}
		if entry.Type().IsRegular() {
			kind := metadata.KindOf(path)
			if kind != metadata.Unsupported {
				candidates = append(candidates, candidate{path: path, kind: kind})
			}
		}
		return nil
	})
	if err != nil {
		return Plan{}, Timings{}, err
	}

	// Workers fill fixed slots so slow files cannot change the output order.
	result.Entries = make([]Entry, len(candidates))
	var durations []time.Duration
	if options.Measure {
		durations = make([]time.Duration, len(candidates))
	}
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(readerLimit, len(candidates)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				var started time.Time
				if options.Measure {
					started = time.Now()
				}
				result.Entries[index] = planEntry(ctx, candidates[index], roots.destination, reader)
				if options.Measure {
					durations[index] = time.Since(started)
				}
			}
		}()
	}
sendJobs:
	for index := range candidates {
		select {
		case jobs <- index:
		case <-ctx.Done():
			break sendJobs
		}
	}
	close(jobs)
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return Plan{}, Timings{}, err
	}
	if err := markConflicts(ctx, &result, roots.destinationExists); err != nil {
		return Plan{}, Timings{}, err
	}
	result.Summary = summarize(result)
	timings := Timings{Elapsed: time.Since(start), MedianFile: median(durations)}
	return result, timings, nil
}

func planEntry(ctx context.Context, file candidate, destination string, reader MetadataReader) Entry {
	info, err := reader.Read(ctx, file.path, file.kind)
	entry := Entry{Source: file.path, Category: "photos", DateSource: "unknown"}
	if file.kind == metadata.Video && err == nil {
		entry.Category, err = classifyVideo(info.Frame)
	}
	if err != nil {
		entry.Category = review
		entry.Error = err.Error()
	}
	if file.kind == metadata.Video {
		entry.Orientation = entry.Category
	}

	datePath := unknownDate
	if !info.Date.Time.IsZero() {
		entry.Date = info.Date.Time.Format(time.DateOnly)
		entry.DateSource = info.Date.Source
		datePath = filepath.Join(info.Date.Time.Format("2006"), info.Date.Time.Format("01"))
	} else if err == nil {
		entry.Reason = "no usable capture or media creation date"
		if file.kind == metadata.Photo {
			entry.Reason = "no usable EXIF DateTimeOriginal"
		}
	}
	entry.Destination = filepath.Join(destination, datePath, entry.Category, filepath.Base(file.path))
	return entry
}

func summarize(p Plan) Summary {
	summary := Summary{Files: len(p.Entries), Errors: len(p.ScanErrors)}
	for _, entry := range p.Entries {
		if entry.Error != "" {
			summary.Errors++
		}
		if entry.Category == review {
			summary.Review++
		}
		if entry.Date == "" {
			summary.UnknownDates++
		}
		if len(entry.Conflicts) > 0 {
			summary.Conflicts++
		}
	}
	return summary
}

func median(durations []time.Duration) time.Duration {
	if len(durations) == 0 {
		return 0
	}
	slices.Sort(durations)
	mid := len(durations) / 2
	if len(durations)%2 == 1 {
		return durations[mid]
	}
	lower, upper := durations[mid-1], durations[mid]
	return lower + (upper-lower)/2
}

func (s Summary) String() string {
	return fmt.Sprintf("Files: %d, errors: %d, review: %d, unknown dates: %d, conflicts: %d",
		s.Files, s.Errors, s.Review, s.UnknownDates, s.Conflicts)
}
