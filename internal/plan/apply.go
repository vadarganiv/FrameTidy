package plan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	StatusCopied   = "copied"
	StatusVerified = "verified, skipped"
	StatusConflict = "conflict"
	StatusError    = "error"
)

var errCopyConflict = errors.New("copy conflict")

type ApplyResult struct {
	Source, Destination string
	Status, Detail      string
}

type ApplySummary struct {
	Copied, Verified, Conflicts, Errors int
}

type copyRequest struct {
	source, destination string
	conflict            string
}

// Apply runs the saved paths in order and reports each completed entry.
func Apply(ctx context.Context, p Plan, report func(ApplyResult)) (ApplySummary, error) {
	var summary ApplySummary
	roots, requests, err := validateApplyPaths(ctx, p)
	if err != nil {
		return summary, err
	}
	sourceDirs, err := openDirectoryPath(ctx, roots.source, false, "")
	if err != nil {
		return summary, fmt.Errorf("open source root: %w", err)
	}
	defer sourceDirs.close()
	sourceLocation, err := directoryLocation(sourceDirs[len(sourceDirs)-1])
	if err != nil {
		return summary, fmt.Errorf("locate source root: %w", err)
	}

	for _, request := range requests {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		result := ApplyResult{Source: request.source, Destination: request.destination}
		if request.conflict != "" {
			result.Status, result.Detail = StatusConflict, request.conflict
		} else {
			copied, err := copyEntry(ctx, request, sourceLocation)
			switch {
			case errors.Is(err, errCopyConflict):
				result.Status, result.Detail = StatusConflict, err.Error()
			case err != nil:
				if ctx.Err() != nil {
					return summary, err
				}
				result.Status, result.Detail = StatusError, err.Error()
			case copied:
				result.Status = StatusCopied
			default:
				result.Status = StatusVerified
			}
		}
		switch result.Status {
		case StatusCopied:
			summary.Copied++
		case StatusVerified:
			summary.Verified++
		case StatusConflict:
			summary.Conflicts++
		case StatusError:
			summary.Errors++
		}
		if report != nil {
			report(result)
		}
	}
	return summary, ctx.Err()
}

func validateApplyPaths(ctx context.Context, p Plan) (roots, []copyRequest, error) {
	if !validAbsolutePath(p.Source) || !validAbsolutePath(p.Destination) {
		return roots{}, nil, errors.New("plan must specify valid absolute source and destination roots")
	}
	resolved, err := resolveRoots(p.Source, p.Destination)
	if err != nil {
		return roots{}, nil, fmt.Errorf("validate plan roots: %w", err)
	}
	if pathKey(filepath.Clean(p.Source)) != pathKey(resolved.source) ||
		pathKey(filepath.Clean(p.Destination)) != pathKey(resolved.destination) {
		return roots{}, nil, errors.New("a plan root now resolves to a different path")
	}

	requests := make([]copyRequest, 0, len(p.Entries))
	targetCounts := make(map[string]int)
	targetParents := make(map[string]bool)
	for index, entry := range p.Entries {
		if err := ctx.Err(); err != nil {
			return roots{}, nil, err
		}
		source, dest := filepath.Clean(entry.Source), filepath.Clean(entry.Destination)
		if !validAbsolutePath(entry.Source) || !fileWithin(resolved.source, source) {
			return roots{}, nil, fmt.Errorf("plan entry %d has an invalid source path %q", index+1, entry.Source)
		}
		if !validAbsolutePath(entry.Destination) || !fileWithin(resolved.destination, dest) {
			return roots{}, nil, fmt.Errorf("plan entry %d has an invalid destination path %q", index+1, entry.Destination)
		}
		requests = append(requests, copyRequest{source: source, destination: dest})
		targetCounts[pathKey(dest)]++
		relative, _ := filepath.Rel(resolved.destination, dest)
		for parent := filepath.Dir(relative); parent != "."; parent = filepath.Dir(parent) {
			targetParents[pathKey(filepath.Join(resolved.destination, parent))] = true
		}
	}
	for index := range requests {
		request := &requests[index]
		key := pathKey(request.destination)
		switch {
		case within(resolved.source, request.destination):
			request.conflict = "destination is inside the source"
		case targetCounts[key] > 1:
			request.conflict = "multiple plan entries have the same destination"
		case targetParents[key]:
			request.conflict = "destination is also a directory required by another entry"
		default:
			relative, _ := filepath.Rel(resolved.destination, request.destination)
			for parent := filepath.Dir(relative); parent != "."; parent = filepath.Dir(parent) {
				if targetCounts[pathKey(filepath.Join(resolved.destination, parent))] > 0 {
					request.conflict = "a destination directory is also a file required by another entry"
					break
				}
			}
		}
	}
	return resolved, requests, nil
}

func fileWithin(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != "." && filepath.IsLocal(relative)
}

func validAbsolutePath(path string) bool {
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return false
	}
	if runtime.GOOS == "windows" {
		path := filepath.Clean(path)
		tail := strings.Trim(path[len(filepath.VolumeName(path)):], "\\")
		if tail != "" {
			for _, component := range strings.Split(tail, "\\") {
				if !filepath.IsLocal(component) || strings.TrimRight(component, " .") != component {
					return false
				}
			}
		}
	}
	return true
}

type openDirectories []*os.File

func (dirs openDirectories) close() {
	for i := len(dirs) - 1; i >= 0; i-- {
		dirs[i].Close()
	}
}

// Open every component in order so a file or link cannot redirect the walk.
// On Windows the handles also prevent open directories from being moved.
func openDirectoryPath(ctx context.Context, path string, create bool, exclude string) (openDirectories, error) {
	var chain []string
	for path := path; ; path = filepath.Dir(path) {
		chain = append(chain, path)
		if filepath.Dir(path) == path {
			break
		}
	}
	var dirs openDirectories
	for i := len(chain) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			dirs.close()
			return nil, err
		}
		dir, err := openPlainDirectory(chain[i])
		if create && errors.Is(err, os.ErrNotExist) {
			mkdirErr := os.Mkdir(chain[i], 0755)
			if mkdirErr != nil && !errors.Is(mkdirErr, os.ErrExist) {
				dirs.close()
				return nil, mkdirErr
			}
			dir, err = openPlainDirectory(chain[i])
		}
		if err != nil {
			dirs.close()
			return nil, err
		}
		dirs = append(dirs, dir)
		if exclude != "" {
			location, err := directoryLocation(dir)
			if err != nil {
				dirs.close()
				return nil, err
			}
			if within(exclude, location) {
				dirs.close()
				return nil, fmt.Errorf("%w: destination directory %q is inside the source", errCopyConflict, chain[i])
			}
		}
	}
	return dirs, nil
}
