//go:build windows

package antigravity

import (
	"errors"
	"os"
	"time"
)

// readFileRetry tolerates transient locks while another process replaces a file.
func readFileRetry(path string) ([]byte, error) {
	const maxAttempts = 20
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var data []byte
		data, err = os.ReadFile(path)
		if err == nil || (!errors.Is(err, errAccessDenied) && !errors.Is(err, errSharingViolation)) {
			return data, err
		}
		if attempt < maxAttempts-1 {
			time.Sleep(min(time.Duration(attempt+1)*5*time.Millisecond, 25*time.Millisecond))
		}
	}
	return nil, err
}
