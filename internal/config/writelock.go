package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The files the harness keeps for the person (the user configuration, auth.json, trust.json, mcp-approvals.json, schedule.json) are
// read, changed and written back whole, with an atomic rename and no lock between processes: two programs that change one at the same
// moment can lose the change that was written first, never leave a half-written file. Inside one process that loss is avoidable, and a
// server that answers many pages at once is exactly where it would happen, so every read-modify-write of such a file in this process
// holds the file's write lock (Save takes it itself). The notes files of the memory tool, which a terminal chat and the web server
// change alike, hold SharedWriteLock, which excludes other processes too.

var (
	writeLocksMu sync.Mutex
	writeLocks   = map[string]*sync.Mutex{}
)

// WriteLock serialises the read-modify-write cycles of one file within this process and returns the function that ends the cycle.
// Callers re-read the file after taking the lock and before they write, so the change of another goroutine is never written over. The
// lock is per file: the path is made absolute and its symbolic links are resolved as far as the path exists (so a file that does not
// exist yet has the lock it will have once it does, and two spellings of one file through a link share one lock). It is not
// reentrant: a caller that holds it must not call Save on the same path. It does nothing across processes.
func WriteLock(path string) (unlock func()) { return writeLock(resolveExisting(path)) }

// writeLock is WriteLock of the resolved path key.
func writeLock(key string) (unlock func()) {
	writeLocksMu.Lock()
	mu := writeLocks[key]
	if mu == nil {
		mu = &sync.Mutex{}
		writeLocks[key] = mu
	}
	writeLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// SharedLockWait is how long SharedWriteLock waits for the lock another process holds before it goes on without it.
var SharedLockWait = 3 * time.Second

// SharedWriteLock is WriteLock across processes too: two terminal chats, or a chat and the web server, that change one file at the
// same moment take turns. After the in-process lock of path it takes an advisory lock (flock; LockFileEx on Windows) on a lock file
// under the state directory, <state>/locks/<hash>.lock, the hash being of the path WriteLock resolves, so no lock file is ever
// written beside a file kept in a project or repository. With state "" it is WriteLock alone. When the file lock cannot be had
// within SharedLockWait (another process holds it that long, the directory cannot be written), it does not hang: it returns the
// in-process lock alone, held, with the error that says why, and the caller goes on and tells the person.
func SharedWriteLock(state, path string) (unlock func(), err error) {
	key := resolveExisting(path)
	inProc := writeLock(key)
	if state == "" {
		return inProc, nil
	}
	sum := sha256.Sum256([]byte(key))
	dir := filepath.Join(state, "locks")
	f, err := func() (*os.File, error) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		return os.OpenFile(filepath.Join(dir, hex.EncodeToString(sum[:12])+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	}()
	if err != nil {
		return inProc, fmt.Errorf("the lock of %s cannot be taken: %w", filepath.Base(path), err)
	}
	deadline := time.Now().Add(SharedLockWait)
	for {
		ok, err := tryLockFile(f)
		if ok {
			return func() { unlockFile(f); f.Close(); inProc() }, nil
		}
		if err == nil && time.Now().After(deadline) {
			err = fmt.Errorf("another process held it for %v", SharedLockWait)
		}
		if err != nil {
			f.Close()
			return inProc, fmt.Errorf("the lock of %s cannot be taken: %w", filepath.Base(path), err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// resolveExisting is path made absolute and clean, with the symbolic links of the part that exists resolved: the file itself when it
// exists, else its nearest existing ancestor joined with the rest. A file that is created later is thereby named as it will be named
// once it exists (on macOS the temporary directory is a link, so the two spellings differ).
func resolveExisting(path string) string {
	abs := filepath.Clean(path)
	if a, err := filepath.Abs(abs); err == nil {
		abs = a
	}
	rest := ""
	for dir := abs; ; {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// LockOpenFile takes the cross-process lock of f, an open file the caller made for it (one it opened safely itself, inside a
// directory it does not let a link lead out of), waiting at most wait. unlock releases the lock and leaves f open for the caller
// to close. An error means the lock was not had: another process held it for wait, or the system has no such lock for f.
func LockOpenFile(f *os.File, wait time.Duration) (unlock func(), err error) {
	deadline := time.Now().Add(wait)
	for {
		ok, err := tryLockFile(f)
		if ok {
			return func() { unlockFile(f) }, nil
		}
		if err != nil {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another process held the lock of %s for %v", filepath.Base(f.Name()), wait)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
