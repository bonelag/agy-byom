package antigravity

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"agy-byom/internal/config"
	"agy-byom/internal/filelock"
)

// syncMu serializes ApplySync/RemoveSync within this process: HTTP handlers
// and CLI code paths can run concurrently in the same gateway process, and
// flock alone would NOT exclude two goroutines of one process (the lock is
// per open-file-description, and the goroutines would each open the file).
var syncMu sync.Mutex

const (
	// syncLockName is the advisory lock file guarding read-modify-write cycles
	// on Antigravity settings surfaces. It lives in agy-byom's OWN config dir,
	// never inside Antigravity's directories.
	syncLockName = "settings-sync.lock"
	// syncLockTimeout bounds how long we wait for a peer process to finish its
	// read-modify-write cycle before giving up with an error.
	syncLockTimeout = 10 * time.Second
)

// lockSyncSettings acquires the cross-process advisory lock covering ALL
// settings surfaces (CLI settings.json, IDE settings.json, env hook / shell
// RCs). Callers must hold syncMu. The OS releases the lock automatically when
// the holding process exits (including crashes), so a leftover lock file on
// disk is never stale — no stale-timeout heuristics are needed.
//
// Antigravity itself does not take this lock, but each surface re-reads its
// file under the lock immediately before rewriting, keeping the read→rename
// window in which a concurrent user edit could be lost as small as possible.
func lockSyncSettings() (func(), error) {
	dir, err := config.DefaultConfigDir()
	if err != nil {
		return nil, err
	}
	return filelock.Acquire(context.Background(), filepath.Join(dir, syncLockName), syncLockTimeout)
}
