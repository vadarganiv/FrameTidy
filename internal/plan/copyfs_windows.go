package plan

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

func openPlainDirectory(path string) (*os.File, error) {
	return openCopyPath(path, true)
}

func openPlainRead(path string) (*os.File, error) {
	return openCopyPath(path, false)
}

func openCopyPath(path string, directory bool) (*os.File, error) {
	name, err := windowsPath(path)
	if err != nil {
		return nil, err
	}
	share := uint32(syscall.FILE_SHARE_READ)
	if directory {
		// Keep directory names in place while allowing concurrent creation of children.
		share |= syscall.FILE_SHARE_WRITE
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, share, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &info); err != nil {
		syscall.CloseHandle(handle)
		return nil, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	attrs := info.FileAttributes
	if attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (attrs&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		syscall.CloseHandle(handle)
		return nil, fmt.Errorf("%w: %q", errSpecialPath, path)
	}
	return os.NewFile(uintptr(handle), path), nil
}

var getFinalPathName = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFinalPathNameByHandleW")

func directoryLocation(dir *os.File) (string, error) {
	// The NT volume path also identifies directories reached through a substituted drive.
	const volumeNameNT = 2
	buffer := make([]uint16, syscall.MAX_PATH)
	for {
		n, _, err := getFinalPathName.Call(dir.Fd(), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), volumeNameNT)
		runtime.KeepAlive(dir)
		if n == 0 {
			return "", &os.PathError{Op: "locate directory", Path: dir.Name(), Err: err}
		}
		if n < uintptr(len(buffer)) {
			return syscall.UTF16ToString(buffer[:n]), nil
		}
		buffer = make([]uint16, n)
	}
}

func publishWithoutReplacement(staged, destination string) (bool, error) {
	oldName, err := windowsPath(staged)
	if err != nil {
		return false, err
	}
	newName, err := windowsPath(destination)
	if err != nil {
		return false, err
	}
	// The staged file is in the same directory. MoveFile fails if newName exists.
	if err := syscall.MoveFile(oldName, newName); err != nil {
		return false, &os.LinkError{Op: "move", Old: staged, New: destination, Err: err}
	}
	return true, nil
}

func isSharingViolation(err error) bool {
	const sharingViolation = syscall.Errno(32) // ERROR_SHARING_VIOLATION
	return errors.Is(err, sharingViolation)
}

func windowsPath(path string) (*uint16, error) {
	switch {
	case strings.HasPrefix(path, `\\?\`):
	case strings.HasPrefix(path, `\\`):
		path = `\\?\UNC\` + path[2:]
	default:
		path = `\\?\` + path
	}
	return syscall.UTF16PtrFromString(path)
}
