//go:build !windows

package antigravity

func defaultWindowsEnvStore() windowsEnvStore {
	return nil
}
