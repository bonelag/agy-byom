//go:build !linux

package main

// listLanguageServers cannot read other processes' environments here, so the
// App check relies on the gateway's own record of model requests.
func listLanguageServers(string) ([]appProcess, bool) { return nil, false }
