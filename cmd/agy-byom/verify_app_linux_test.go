//go:build linux

package main

import "testing"

func TestProcStatStartTicks(t *testing.T) {
	// comm contains a space and a ")" to prove the parser counts after the last one.
	stat := "1694513 (language (server) S 1 1694513 1694513 0 -1 4194560 100 0 0 0 5 6 0 0 20 0 9 0 12345678 1000 200 18446744073709551615"
	got, ok := procStatStartTicks(stat)
	if !ok || got != 12345678 {
		t.Fatalf("got %d ok=%v, want 12345678", got, ok)
	}
	if _, ok := procStatStartTicks("garbage"); ok {
		t.Fatal("malformed stat must not parse")
	}
}
