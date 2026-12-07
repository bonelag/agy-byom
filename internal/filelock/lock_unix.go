//go:build unix

package filelock

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// lockFileExclusive takes an exclusive advisory flock, retrying until the
// timeout expires. The kernel drops the lock when the process exits, even on
// crash, so lock files never go stale.
func lockFileExclusive(ctx context.Context, f *os.File, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return err
		}
		if err := waitForRetry(ctx, deadline); err != nil {
			return err
		}
	}
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

// waitForRetry sleeps one retry interval, aborting early on ctx cancellation
// or when the deadline has passed.
func waitForRetry(ctx context.Context, deadline time.Time) error {
	if time.Now().After(deadline) {
		return ErrTimeout
	}
	timer := time.NewTimer(retryInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
