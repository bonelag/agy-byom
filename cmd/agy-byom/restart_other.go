//go:build !linux && !darwin && !windows

package main

func platformRestartHost(string, string) restartHost {
	unsupported := func() ([]appInstance, error) { return nil, errRestartUnsupported }
	return restartHost{Find: unsupported}
}
