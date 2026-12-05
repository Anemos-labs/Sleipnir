package config

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSharedWriteLockExcludesAnotherProcessAndDoesNotHang has another process (this test binary again) hold the lock of a file:
// this process does not get it, gives up after SharedLockWait with an error while still holding the in-process lock, and gets it
// once the other process lets go. The lock file is under the state directory, never beside the file.
func TestSharedWriteLockExcludesAnotherProcessAndDoesNotHang(t *testing.T) {
	dir := t.TempDir()
	file, state := filepath.Join(dir, "repo", "notes.md"), filepath.Join(dir, "state")
	cmd := exec.Command(os.Args[0], "-test.run=^TestSharedWriteLockHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), "CONFIG_LOCK_HELPER_FILE="+file, "CONFIG_LOCK_HELPER_STATE="+state)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer stdin.Close()
	held := false
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		if strings.TrimSpace(sc.Text()) == "held" {
			held = true
			break
		}
	}
	if !held {
		t.Fatal("the helper did not take the lock")
	}

	old := SharedLockWait
	SharedLockWait = 200 * time.Millisecond
	defer func() { SharedLockWait = old }()
	start := time.Now()
	unlock, err := SharedWriteLock(state, file)
	if err == nil || !strings.Contains(err.Error(), "another process") {
		t.Errorf("the lock another process holds was had: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("waited %v for a lock another process holds", took)
	}
	unlock() // the in-process lock was held all the same

	stdin.Close() // the helper lets go and exits
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper: %v", err)
	}
	SharedLockWait = 5 * time.Second
	unlock, err = SharedWriteLock(state, file)
	if err != nil {
		t.Fatalf("the lock was not had once the other process let go: %v", err)
	}
	unlock()
	if ents, err := os.ReadDir(filepath.Join(state, "locks")); err != nil || len(ents) != 1 {
		t.Errorf("one lock file under <state>/locks: %v %v", ents, err)
	}
	if _, err := os.Stat(filepath.Dir(file)); err == nil {
		t.Errorf("nothing is written beside the locked file")
	}
}

// TestSharedWriteLockHelperProcess holds the lock of a file until its standard input closes, for
// TestSharedWriteLockExcludesAnotherProcessAndDoesNotHang; it does nothing when run by itself.
func TestSharedWriteLockHelperProcess(t *testing.T) {
	file := os.Getenv("CONFIG_LOCK_HELPER_FILE")
	if file == "" {
		t.Skip("a helper of TestSharedWriteLockExcludesAnotherProcessAndDoesNotHang")
	}
	unlock, err := SharedWriteLock(os.Getenv("CONFIG_LOCK_HELPER_STATE"), file)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	os.Stdout.WriteString("held\n")
	_, _ = bufio.NewReader(os.Stdin).ReadString(0) // until the parent closes it
}
