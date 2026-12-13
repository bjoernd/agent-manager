package atomicfile

import (
	"context"
	"time"
)

func lockFilePath(path string) string {
	return path + ".lock"
}

func retryLock(ctx context.Context, try func() (bool, error)) error {
	for {
		locked, err := try()
		if err != nil || locked {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}
