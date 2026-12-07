package filelock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAcquireExcludesSecondHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json.lock")
	release, err := Acquire(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}

	got := make(chan error, 1)
	go func() {
		r2, err := Acquire(context.Background(), path, time.Second)
		if err == nil {
			r2()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("second acquire succeeded while first held (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("second acquire failed after release: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second acquire never completed after release")
	}
}

func TestAcquireTimeoutReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json.lock")
	release, err := Acquire(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer release()

	start := time.Now()
	if _, err := Acquire(context.Background(), path, 150*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("want ErrTimeout, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout not bounded: %v", time.Since(start))
	}
}

func TestAcquireContextCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json.lock")
	release, err := Acquire(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	if _, err := Acquire(ctx, path, 30*time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestReleaseIsIdempotentAndFreesLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "store.json.lock")
	release, err := Acquire(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	release()
	release() // must not double-unlock someone else's lock
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("lock file should exist: %v", err)
	}
	r2, err := Acquire(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	r2()
}
