package plan

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

var errSpecialPath = errors.New("path is a link or has the wrong file type")

func copyEntry(ctx context.Context, request copyRequest, sourceLocation string) (bool, error) {
	sourceDirs, err := openDirectoryPath(ctx, filepath.Dir(request.source), false, "")
	if err != nil {
		return false, fmt.Errorf("open source directory: %w", err)
	}
	defer sourceDirs.close()

	source, sourceInfo, err := readRegularFile(request.source)
	if err != nil {
		return false, fmt.Errorf("open source file: %w", err)
	}
	defer source.Close()

	destinationDirs, err := openDirectoryPath(ctx, filepath.Dir(request.destination), true, sourceLocation)
	if errors.Is(err, errSpecialPath) {
		return false, fmt.Errorf("%w: %v", errCopyConflict, err)
	}
	if err != nil {
		return false, fmt.Errorf("open destination directory: %w", err)
	}
	defer destinationDirs.close()

	exists, err := verifyExisting(ctx, source, sourceInfo, request.destination)
	if exists || err != nil {
		return false, err
	}
	return copyAndPublish(ctx, source, sourceInfo, request.destination)
}

func readRegularFile(path string) (*os.File, os.FileInfo, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: %q", errSpecialPath, path)
	}
	file, err := openPlainRead(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && (!info.Mode().IsRegular() || !os.SameFile(before, info)) {
		err = fmt.Errorf("file changed while opening %q", path)
	}
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

func verifyExisting(ctx context.Context, source *os.File, sourceInfo os.FileInfo, destination string) (bool, error) {
	existing, existingInfo, err := openExistingDestination(ctx, destination)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	case errors.Is(err, errSpecialPath):
		return true, fmt.Errorf("%w: %v", errCopyConflict, err)
	case err != nil:
		return true, fmt.Errorf("open existing destination: %w", err)
	}
	defer existing.Close()
	if sourceInfo.Size() != existingInfo.Size() {
		return true, fmt.Errorf("%w: existing destination has a different size", errCopyConflict)
	}
	sourceDigest, err := readDigest(ctx, source, sourceInfo)
	if err != nil {
		return true, fmt.Errorf("verify source file: %w", err)
	}
	existingDigest, err := readDigest(ctx, existing, existingInfo)
	if err != nil {
		return true, fmt.Errorf("verify existing destination: %w", err)
	}
	if sourceDigest != existingDigest {
		return true, fmt.Errorf("%w: existing destination has different content", errCopyConflict)
	}
	if err := checkSnapshot(source.Name(), sourceInfo); err != nil {
		return true, err
	}
	return true, ctx.Err()
}

func openExistingDestination(ctx context.Context, path string) (*os.File, os.FileInfo, error) {
	const retries = 5
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		file, info, err := readRegularFile(path)
		if !isSharingViolation(err) || attempt == retries {
			return file, info, err
		}
		// A competing MoveFile can make the name visible before its handle closes.
		timer := time.NewTimer(40 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func copyAndPublish(ctx context.Context, source *os.File, sourceInfo os.FileInfo, destination string) (copied bool, err error) {
	staged, err := os.CreateTemp(filepath.Dir(destination), ".frametidy-*.tmp")
	if err != nil {
		return false, fmt.Errorf("create temporary file: %w", err)
	}
	stagedPath := staged.Name()
	createdInfo, statErr := staged.Stat()
	consumed := false
	defer func() {
		staged.Close()
		if !consumed {
			if cleanupErr := removeTemporary(stagedPath, createdInfo); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("remove temporary file: %w", cleanupErr))
			}
		}
	}()
	if statErr != nil {
		return false, fmt.Errorf("stat temporary file: %w", statErr)
	}

	written, err := transferDigest(ctx, staged, source)
	if err != nil {
		return false, fmt.Errorf("write temporary file: %w", err)
	}
	if written.size != sourceInfo.Size() {
		return false, errors.New("source size changed while copying")
	}
	if err := staged.Sync(); err != nil {
		return false, fmt.Errorf("flush temporary file: %w", err)
	}
	if err := staged.Close(); err != nil {
		return false, fmt.Errorf("close temporary file: %w", err)
	}
	verifier, stagedInfo, err := readRegularFile(stagedPath)
	if err != nil {
		return false, fmt.Errorf("reopen temporary file: %w", err)
	}
	if !os.SameFile(createdInfo, stagedInfo) {
		verifier.Close()
		return false, fmt.Errorf("temporary file changed: %q", stagedPath)
	}
	verified, err := readDigest(ctx, verifier, stagedInfo)
	closeErr := verifier.Close()
	if err != nil {
		return false, fmt.Errorf("verify temporary file: %w", err)
	}
	if written != verified {
		return false, errors.New("temporary file content does not match source")
	}
	if closeErr != nil {
		return false, fmt.Errorf("close verified temporary file: %w", closeErr)
	}
	if err := checkSnapshot(stagedPath, stagedInfo); err != nil {
		return false, err
	}
	if err := checkSnapshot(source.Name(), sourceInfo); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	consumed, err = publishWithoutReplacement(stagedPath, destination)
	if err != nil {
		// Another run may have published the file after our first check.
		exists, verifyErr := verifyExisting(ctx, source, sourceInfo, destination)
		if exists || verifyErr != nil {
			return false, verifyErr
		}
		return false, fmt.Errorf("publish temporary file: %w", err)
	}
	return true, nil
}

func removeTemporary(path string, created os.FileInfo) error {
	if created != nil {
		current, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !os.SameFile(created, current) {
			return fmt.Errorf("temporary file changed: %q", path)
		}
	}
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

type fileDigest struct {
	size int64
	hash [sha256.Size]byte
}

func transferDigest(ctx context.Context, dst io.Writer, src io.Reader) (fileDigest, error) {
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hash), cancelableReader{ctx: ctx, reader: src})
	if err != nil {
		return fileDigest{}, err
	}
	return fileDigest{size: n, hash: [sha256.Size]byte(hash.Sum(nil))}, nil
}

func readDigest(ctx context.Context, file *os.File, before os.FileInfo) (fileDigest, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fileDigest{}, err
	}
	digest, err := transferDigest(ctx, io.Discard, file)
	if err != nil {
		return fileDigest{}, err
	}
	if digest.size != before.Size() {
		return fileDigest{}, fmt.Errorf("size changed while reading %q", file.Name())
	}
	return digest, checkSnapshot(file.Name(), before)
}

func checkSnapshot(path string, before os.FileInfo) error {
	now, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !now.Mode().IsRegular() || !os.SameFile(before, now) || before.Size() != now.Size() || !before.ModTime().Equal(now.ModTime()) {
		return fmt.Errorf("file changed during copying or verification: %q", path)
	}
	return nil
}

type cancelableReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r cancelableReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
