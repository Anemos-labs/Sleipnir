//go:build !unix && !windows

package config

import "os"

// tryLockFile always succeeds where file locks are not used: the in-process lock of a path still orders one process's writers, but
// two processes are not excluded.
func tryLockFile(*os.File) (bool, error) { return true, nil }

// unlockFile does nothing where file locks are not used.
func unlockFile(*os.File) {}
