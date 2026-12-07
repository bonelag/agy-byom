//go:build windows

package filelock

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
	"unsafe"
)

// Windows advisory locking via LockFileEx (kernel32), stdlib syscall only —
// keeps the repo zero-dependency. Like flock, the OS releases the lock when
// the owning process exits or the handle closes, so crashes never leave a
// stale lock.
var (
	modkernel32      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = modkernel32.NewProc("LockFileEx")
	procUnlockFileEx = modkernel32.NewProc("UnlockFileEx")
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
	// ERROR_LOCK_VIOLATION: byte range already locked by another process.
	errLockViolation = syscall.Errno(33)
)

func lockFileExclusive(ctx context.Context, f *os.File, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	overlapped := new(syscall.Overlapped)
	for {
		r1, _, err := procLockFileEx.Call(
			f.Fd(),
			uintptr(lockfileExclusiveLock|lockfileFailImmediately),
			0,
			1, 0, // lock 1 byte at offset 0
			uintptr(unsafe.Pointer(overlapped)),
		)
		if r1 != 0 {
			return nil
		}
		// Only ERROR_LOCK_VIOLATION is retryable. ERROR_IO_PENDING
		// (997) means the lock is pending on an overlapped handle:
		// retrying (or closing the handle) would leave a phantom lock,
		// so surface it as an error instead.
		if !errors.Is(err, errLockViolation) {
			return err
		}
		if err := waitForRetry(ctx, deadline); err != nil {
			return err
		}
	}
}

func unlockFile(f *os.File) error {
	overlapped := new(syscall.Overlapped)
	r1, _, err := procUnlockFileEx.Call(
		f.Fd(),
		0,
		1, 0,
		uintptr(unsafe.Pointer(overlapped)),
	)
	if r1 == 0 {
		return err
	}
	return nil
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
