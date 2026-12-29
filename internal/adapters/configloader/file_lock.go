package configloader

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type lockMode bool

const (
	lockShared    lockMode = false
	lockExclusive lockMode = true

	lockRetryInterval = 25 * time.Millisecond
)

func waitForLock(ctx context.Context, path string, mode lockMode) (release func(), err error) {
	for {
		file, err := openLocked(path, mode)
		if err == nil {
			return func() { _ = file.Close() }, nil
		}
		if !errors.Is(err, errLockHeld) {
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("another gh-preflight still holds %s: %w", path, ctx.Err())
		case <-time.After(lockRetryInterval):
		}
	}
}
