//go:build !unix && !windows

package filelock

import (
	"context"
	"os"
	"time"
)

// Fallback for platforms without flock/LockFileEx support (e.g. plan9, js).
// Callers' in-process mutexes still serialize there.
func lockFileExclusive(ctx context.Context, f *os.File, timeout time.Duration) error { return nil }

func unlockFile(f *os.File) error { return nil }
