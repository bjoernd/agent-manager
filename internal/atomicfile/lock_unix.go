//go:build !windows

package atomicfile

import (
	"os"
	"path/filepath"
	"syscall"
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
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() error {
		return file.Close()
	}, nil
}
