//go:build !windows

package antigravity

import "os"

func readFileRetry(path string) ([]byte, error) {
	return os.ReadFile(path)
}
