// Package filelock provides a cross-process advisory file lock (flock on
// unix, LockFileEx on Windows) for read→modify→rename cycles on shared files.
//
// Locks are per open-file-description: two goroutines of ONE process that
// each open the lock file WOULD both acquire it. Callers that may run
// concurrently in-process must additionally serialize with a mutex or a
// shared depth-counted hold (see SIWCManager.lockStore and
// antigravity.syncMu) before calling Acquire.
//
// The OS releases the lock when the holding process exits, including on
// crash, so a leftover lock file on disk is never stale — no stale-timeout
// heuristics are needed.
//
// Lock files must NEVER be unlinked while in use: unlinking frees the
// name, so a concurrent Acquire would create a fresh file and lock a
// DIFFERENT inode than the one the current holder locked — two holders
// would then believe they own the lock. Leave lock files on disk.
package filelock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ErrTimeout is returned (wrapped) when the lock could not be acquired
// within the timeout, or the context was cancelled while waiting.
var ErrTimeout = errors.New("file lock wait timed out")

const retryInterval = 50 * time.Millisecond

// Acquire takes the exclusive advisory lock on lockPath, creating the file
// (and its parent directory, 0700) when missing. It retries until timeout
// elapses or ctx is done; on failure it returns a wrapped ErrTimeout or the
// underlying OS error, never a held lock. The returned release func unlocks
// and closes the file; call it exactly once.
func Acquire(ctx context.Context, lockPath string, timeout time.Duration) (release func(), err error) {
	dir := filepath.Dir(lockPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create lock dir: %w", err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := lockFileExclusive(ctx, f, timeout); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("acquire lock %s: %w", filepath.Base(lockPath), err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = unlockFile(f)
			_ = f.Close()
		})
	}, nil
}
