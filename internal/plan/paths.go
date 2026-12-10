package plan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

type roots struct {
	source, destination string
	destinationExists   bool
}

func resolveRoots(source, destination string) (roots, error) {
	src, err := filepath.Abs(source)
	if err != nil {
		return roots{}, fmt.Errorf("resolve --src: %w", err)
	}
	dst, err := filepath.Abs(destination)
	if err != nil {
		return roots{}, fmt.Errorf("resolve --dst: %w", err)
	}
	if within(src, dst) {
		return roots{}, errors.New("--dst must be outside --src")
	}
	sourceInfo, err := os.Lstat(src)
	if err != nil {
		return roots{}, fmt.Errorf("read --src: %w", err)
	}
	if !sourceInfo.IsDir() {
		return roots{}, errors.New("--src must be a directory rather than a link or file")
	}
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return roots{}, fmt.Errorf("resolve --src: %w", err)
	}

	ancestor, missing, err := existingDirectoryAncestor(dst)
	if err != nil {
		return roots{}, fmt.Errorf("resolve --dst: %w", err)
	}
	dst = ancestor
	for i := len(missing) - 1; i >= 0; i-- {
		dst = filepath.Join(dst, missing[i])
	}
	if within(src, dst) {
		return roots{}, errors.New("--dst resolves inside --src")
	}
	for directory := ancestor; ; directory = filepath.Dir(directory) {
		info, err := os.Stat(directory)
		if err != nil {
			return roots{}, fmt.Errorf("read --dst ancestor: %w", err)
		}
		if os.SameFile(sourceInfo, info) {
			return roots{}, errors.New("--dst resolves inside --src")
		}
		if filepath.Dir(directory) == directory {
			break
		}
	}
	return roots{source: src, destination: dst, destinationExists: len(missing) == 0}, nil
}

// Resolve an existing ancestor to check aliases even when --dst is new.
func existingDirectoryAncestor(path string) (string, []string, error) {
	var missing []string
	for {
		_, err := os.Lstat(path)
		switch {
		case err == nil:
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				return "", nil, err
			}
			// On Windows EvalSymlinks can leave a junction at the final
			// path component. Require a directory after resolving links.
			info, err := os.Lstat(resolved)
			if err != nil {
				return "", nil, err
			}
			if !info.IsDir() {
				return "", nil, fmt.Errorf("%q is not a regular directory", path)
			}
			return resolved, missing, nil
		case !errors.Is(err, fs.ErrNotExist) || filepath.Dir(path) == path:
			return "", nil, err
		default:
			missing = append(missing, filepath.Base(path))
			path = filepath.Dir(path)
		}
	}
}

func within(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func pathKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(path)
	}
	return path
}

func markConflicts(ctx context.Context, p *Plan, destinationExists bool) error {
	claimed := make(map[string]int)
	directories := map[string]destinationState{".": {exists: destinationExists}}
	const duplicate = "multiple source files map to this path"
	for index := range p.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry := &p.Entries[index]
		key := pathKey(entry.Destination)
		if first, ok := claimed[key]; ok {
			if conflicts := p.Entries[first].Conflicts; !slices.Contains(conflicts, duplicate) {
				p.Entries[first].Conflicts = append(conflicts, duplicate)
			}
			entry.Conflicts = append(entry.Conflicts, duplicate)
		} else {
			claimed[key] = index
		}

		if within(p.Source, entry.Destination) {
			entry.Conflicts = append(entry.Conflicts, "destination is inside the source")
			continue
		}
		if !filepath.IsLocal(filepath.Base(entry.Source)) {
			entry.Conflicts = append(entry.Conflicts, "invalid destination file name")
			continue
		}
		parent, err := filepath.Rel(p.Destination, filepath.Dir(entry.Destination))
		if err != nil || !filepath.IsLocal(parent) {
			entry.Conflicts = append(entry.Conflicts, "destination path is outside the destination root")
			continue
		}
		state := checkDirectory(p.Destination, parent, directories)
		if state.conflict != "" {
			entry.Conflicts = append(entry.Conflicts, state.conflict)
		} else if state.exists {
			_, err := os.Lstat(entry.Destination)
			switch {
			case err == nil:
				entry.Conflicts = append(entry.Conflicts, "destination already exists")
			case !errors.Is(err, fs.ErrNotExist):
				entry.Conflicts = append(entry.Conflicts, fmt.Sprintf("cannot check destination: %v", err))
			}
		}
	}
	return nil
}

type destinationState struct {
	exists   bool
	conflict string
}

func checkDirectory(root, relative string, cache map[string]destinationState) destinationState {
	if state, ok := cache[relative]; ok {
		return state
	}
	state := checkDirectory(root, filepath.Dir(relative), cache)
	if state.exists {
		path := filepath.Join(root, relative)
		info, err := os.Lstat(path)
		switch {
		case err == nil && info.IsDir():
		case err == nil:
			state = destinationState{conflict: fmt.Sprintf("destination parent %q is a file or link", path)}
		case errors.Is(err, fs.ErrNotExist):
			state = destinationState{}
		default:
			state = destinationState{conflict: fmt.Sprintf("cannot check destination parent: %v", err)}
		}
	}
	cache[relative] = state
	return state
}
