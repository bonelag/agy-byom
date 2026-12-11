//go:build !windows

package version

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// SwapBinary replaces targetPath with stagedPath atomically, ensuring 0755
// permissions and falling back to copy+chmod+rename when crossing filesystems.
func SwapBinary(stagedPath, targetPath string) error {
	if stagedPath == "" || targetPath == "" {
		return errors.New("stagedPath and targetPath are required")
	}
	if err := os.Chmod(stagedPath, 0o755); err != nil {
		return fmt.Errorf("chmod staged binary: %w", err)
	}
	err := os.Rename(stagedPath, targetPath)
	if err == nil {
		CleanupStaleUpdateFiles(targetPath)
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return fmt.Errorf("replace binary %s: %w", targetPath, err)
	}
	return swapBinaryCrossDevice(stagedPath, targetPath)
}

func swapBinaryCrossDevice(stagedPath, targetPath string) error {
	src, err := os.Open(stagedPath)
	if err != nil {
		return fmt.Errorf("open staged binary: %w", err)
	}
	defer src.Close()

	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("prepare target directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".agy-byom-swap-*")
	if err != nil {
		return fmt.Errorf("create swap temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("copy staged binary: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod swap temp binary: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync swap temp binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close swap temp binary: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("atomic swap binary %s: %w", targetPath, err)
	}
	cleanup = false
	_ = os.Remove(stagedPath)
	CleanupStaleUpdateFiles(targetPath)
	return nil
}
