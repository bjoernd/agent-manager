package atomicfile

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Lock serializes writers of path across processes. The lock file remains in
// place so a later writer cannot create a different lock for the same file.
func Lock(path string) (func() error, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(lockFilePath(path), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	overlapped := new(windows.Overlapped)
	if err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, overlapped); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() error {
		return file.Close()
	}, nil
}
