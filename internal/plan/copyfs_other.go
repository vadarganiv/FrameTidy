//go:build !windows

package plan

import (
	"fmt"
	"os"
	"path/filepath"
)

func openPlainDirectory(path string) (*os.File, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, fmt.Errorf("%w: %q", errSpecialPath, path)
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	current, err := dir.Stat()
	if err == nil && !os.SameFile(before, current) {
		err = fmt.Errorf("directory changed while opening %q", path)
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func openPlainRead(path string) (*os.File, error) {
	return os.Open(path)
}

func directoryLocation(dir *os.File) (string, error) {
	return filepath.EvalSymlinks(dir.Name())
}

func publishWithoutReplacement(staged, destination string) (bool, error) {
	// Link creates the final name exclusively and leaves the temporary link for cleanup.
	return false, os.Link(staged, destination)
}

func isSharingViolation(error) bool {
	return false
}
