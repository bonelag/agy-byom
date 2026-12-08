//go:build windows

package antigravity

import (
	"syscall"
	"time"
	"unsafe"
)

const (
	moveFileReplaceExisting = 0x1
	moveFileWriteThrough    = 0x8
	errAccessDenied         = syscall.Errno(5)
	errSharingViolation     = syscall.Errno(32)
)

var moveFileExW = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

// replaceFile atomically replaces dst with src on Windows. os.Rename does not
// replace an existing destination on Windows, unlike Unix platforms.
// Concurrent readers or renamers on Windows can transiently return
// ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION, so retry briefly.
func replaceFile(src, dst string) error {
	srcPtr, err := syscall.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := syscall.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	const maxAttempts = 20
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		r1, _, callErr := moveFileExW.Call(
			uintptr(unsafe.Pointer(srcPtr)),
			uintptr(unsafe.Pointer(dstPtr)),
			moveFileReplaceExisting|moveFileWriteThrough,
		)
		if r1 != 0 {
			return nil
		}
		if callErr != errAccessDenied && callErr != errSharingViolation {
			if callErr != syscall.Errno(0) {
				return callErr
			}
			return syscall.EINVAL
		}
		lastErr = callErr
		if attempt < maxAttempts-1 {
			time.Sleep(min(time.Duration(attempt+1)*5*time.Millisecond, 30*time.Millisecond))
		}
	}
	return lastErr
}
