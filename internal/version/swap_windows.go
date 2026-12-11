//go:build windows

package version

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

const (
	winErrAccessDenied     = syscall.Errno(5)
	winErrSharingViolation = syscall.Errno(32)
)

// SwapBinary replaces targetPath with stagedPath on Windows. It cleans up any
// stale .old file best-effort, tries direct rename with bounded retry, and if
// targetPath is locked by a running process, renames targetPath -> targetPath+".old"
// before moving stagedPath -> targetPath (rolling back .old -> targetPath on error).
func SwapBinary(stagedPath, targetPath string) error {
	if stagedPath == "" || targetPath == "" {
		return errors.New("stagedPath and targetPath are required")
	}
	if _, err := os.Stat(stagedPath); err != nil {
		return fmt.Errorf("stat staged binary: %w", err)
	}

	oldPath := targetPath + ".old"
	_ = os.Remove(oldPath)

	directErr := renameWithRetry(stagedPath, targetPath, 4, 25*time.Millisecond)
	if directErr == nil {
		CleanupStaleUpdateFiles(targetPath)
		return nil
	}

	if _, statErr := os.Stat(targetPath); errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("install staged binary %s: %w", targetPath, directErr)
	}

	// Target exists and could not be overwritten directly (typical when the
	// running .exe is locked). Move target aside to .old (falling back to a
	// timestamped .old.<ns> if an earlier .old is still locked by another process),
	// swap in stagedPath, and roll back on failure.
	backupPath := oldPath
	if remErr := os.Remove(oldPath); remErr != nil {
		if _, statOldErr := os.Stat(oldPath); statOldErr == nil {
			backupPath = fmt.Sprintf("%s.old.%d", targetPath, time.Now().UnixNano())
		}
	}
	if oldErr := renameWithRetry(targetPath, backupPath, 6, 30*time.Millisecond); oldErr != nil {
		return fmt.Errorf("move running binary aside (%s -> %s): %w (direct replace failed: %v)", targetPath, backupPath, oldErr, directErr)
	}

	if swapErr := renameWithRetry(stagedPath, targetPath, 6, 30*time.Millisecond); swapErr != nil {
		if rbErr := renameWithRetry(backupPath, targetPath, 6, 30*time.Millisecond); rbErr != nil {
			return fmt.Errorf("install staged binary failed (%w) and rollback failed (%v)", swapErr, rbErr)
		}
		return fmt.Errorf("install staged binary failed (rolled back): %w", swapErr)
	}

	// Best-effort cleanup of .old and stale staging siblings; if any file is
	// still locked by an exiting process it will be cleaned up on next startup
	// or update.
	CleanupStaleUpdateFiles(targetPath)
	return nil
}

func renameWithRetry(src, dst string, maxAttempts int, maxBackoff time.Duration) error {
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := os.Rename(src, dst)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isTransientLockErr(err) || attempt == maxAttempts-1 {
			break
		}
		delay := time.Duration(attempt+1) * 10 * time.Millisecond
		if delay > maxBackoff {
			delay = maxBackoff
		}
		time.Sleep(delay)
	}
	return lastErr
}

func isTransientLockErr(err error) bool {
	return errors.Is(err, winErrAccessDenied) ||
		errors.Is(err, winErrSharingViolation) ||
		errors.Is(err, os.ErrPermission)
}
