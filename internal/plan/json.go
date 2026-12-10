package plan

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// WriteJSON writes an indented, UTF-8 plan.
func WriteJSON(w io.Writer, p Plan) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(p)
}

// ReadPlan accepts the JSON emitted by plan, including files saved with a UTF-8 BOM.
func ReadPlan(r io.Reader) (Plan, error) {
	input := bufio.NewReader(r)
	prefix, _ := input.Peek(3)
	switch {
	case string(prefix) == "\xef\xbb\xbf":
		input.Discard(3)
	case strings.HasPrefix(string(prefix), "\xff\xfe"), strings.HasPrefix(string(prefix), "\xfe\xff"):
		return Plan{}, errors.New("plan is encoded as UTF-16; use 'frametidy plan --out <file>' to save a UTF-8 plan directly")
	}
	decoder := json.NewDecoder(input)
	var p Plan
	if err := decoder.Decode(&p); err != nil {
		return Plan{}, fmt.Errorf("decode plan: %w", err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return Plan{}, errors.New("expected exactly one JSON plan")
	}
	if p.Entries == nil {
		return Plan{}, errors.New("plan must contain an entries array")
	}
	return p, nil
}

// SaveJSON publishes a complete UTF-8 plan to a new file outside the source.
func SaveJSON(ctx context.Context, p Plan, filename string) (err error) {
	path, err := filepath.Abs(filename)
	if err != nil {
		return err
	}
	if !validAbsolutePath(path) || within(p.Source, path) {
		return errors.New("plan output must be a valid file path outside the source")
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("plan output %q: %w", path, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	sourceDirs, err := openDirectoryPath(ctx, p.Source, false, "")
	if err != nil {
		return err
	}
	defer sourceDirs.close()
	sourceLocation, err := directoryLocation(sourceDirs[len(sourceDirs)-1])
	if err != nil {
		return err
	}
	parent := filepath.Dir(path)
	outputDirs, err := openDirectoryPath(ctx, parent, false, sourceLocation)
	if err != nil {
		return err
	}
	defer outputDirs.close()

	staged, err := os.CreateTemp(parent, ".frametidy-plan-*.tmp")
	if err != nil {
		return err
	}
	info, statErr := staged.Stat()
	consumed := false
	defer func() {
		staged.Close()
		if !consumed {
			err = errors.Join(err, removeTemporary(staged.Name(), info))
		}
	}()
	if statErr != nil {
		return statErr
	}
	if err := WriteJSON(staged, p); err != nil {
		return err
	}
	if err := staged.Sync(); err != nil {
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	consumed, err = publishWithoutReplacement(staged.Name(), path)
	return err
}
