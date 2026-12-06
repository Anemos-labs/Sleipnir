package env

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Two processes that share a work directory (a benchmark running several models at once) may build the same snapshot at
// the same time. A setup command is tracked by a marker in its environment so that whatever it leaves behind can be swept
// once it is done; when that marker was the same in both processes, the one that finished first killed the other's setup
// (exit status 137 with no output), and its rollouts failed as infrastructure errors.
func TestTwoManagersBuildingTheSameSnapshotDoNotKillEachOthersSetup(t *testing.T) {
	r, base := mathxRepo(t)
	root := filepath.Join(t.TempDir(), "root")
	state := t.TempDir()
	task := mathxTask(r, base)
	// Both setups start before either goes on (a barrier, not a delay); the first to pass it finishes at once, the other
	// keeps running for a while, as a slow `go mod download` would, while the first one's manager cleans up after its setup.
	task.Setup = []string{fmt.Sprintf(`s=%[1]s; touch "$s/started.$$"; while [ "$(ls "$s" | grep -c '^started')" -lt 2 ]; do sleep 0.02; done; `+
		`if %[2]s; then exit 0; fi; sleep 2; touch "$s/second-survived"`, state, firstToArrive(`$s/first`))}

	managers := []*Workspaces{
		newManager(t, func(o *WorkspaceOptions) { o.Root = root }),
		newManager(t, func(o *WorkspaceOptions) { o.Root = root }),
	}
	errs := make([]error, len(managers))
	took := make([]time.Duration, len(managers))
	var wg sync.WaitGroup
	for i, m := range managers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			w, err := m.Prepare(ctxT(t), task, fmt.Sprintf("s%d", i))
			took[i] = time.Since(start)
			if err == nil {
				defer func() { _ = w.Cleanup() }()
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("manager %d: %v", i, err)
		}
	}
	if _, err := os.Stat(filepath.Join(state, "second-survived")); err != nil {
		// What ran, for a failure that has not been reproduced: each Prepare's time, the barrier's files and every setup log
		// the shared root holds.
		var names []string
		if ents, derr := os.ReadDir(state); derr == nil {
			for _, e := range ents {
				names = append(names, e.Name())
			}
		}
		logs, _ := filepath.Glob(filepath.Join(root, "snaps", "*", "setup.log"))
		var b strings.Builder
		for _, l := range logs {
			raw, _ := os.ReadFile(l)
			fmt.Fprintf(&b, "\n%s:\n%s", l, raw)
		}
		t.Errorf("the slower setup was killed before it finished: %v\nPrepare took %v; state holds %v; setup logs:%s", err, took, names, b.String())
	}
}

// firstToArrive is a shell condition that holds for exactly one of the shells that evaluate it with the same path: the
// shell itself creates the file with O_EXCL (noclobber), so no external program decides. `mkdir` is not such a lock
// everywhere: uutils coreutils (the mkdir of Ubuntu 26.04) checks whether the path exists before creating it, and two
// shells that reach it together both succeed.
func firstToArrive(path string) string {
	return fmt.Sprintf(`(set -C; : > "%s") 2>/dev/null`, path)
}

// The lock the test above relies on must not depend on how the host's coreutils create a directory: here every mkdir
// succeeds, as two racing uutils mkdirs on one path both do, and still exactly one of the shells that arrive together wins.
func TestFirstToArriveHasOneWinnerWhenMkdirIsNotALock(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "mkdir"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The directory is the script's argument, not part of its text, so no path can change how the script parses.
	script := `s="$1"; touch "$s/started.$$"; while [ "$(ls "$s" | grep -c '^started')" -lt 2 ]; do sleep 0.01; done; ` +
		`if ` + firstToArrive(`$s/first`) + `; then echo won; fi`
	for round := range 20 {
		state := t.TempDir()
		// A hang guard: a shell whose peer never starts would wait at the barrier for good. The first failure ends the other.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		outs := make([][]byte, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range outs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script, "sh", state)
				cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
				outs[i], errs[i] = cmd.Output()
				if errs[i] != nil {
					cancel()
				}
			}()
		}
		wg.Wait()
		cancel()
		if errs[0] != nil || errs[1] != nil { // both: a shell the failure of its peer ended reports only that it was killed
			t.Fatalf("round %d: shell 0: %v; shell 1: %v", round, errs[0], errs[1])
		}
		won := 0
		for i := range outs {
			if strings.TrimSpace(string(outs[i])) == "won" {
				won++
			}
		}
		if won != 1 {
			t.Fatalf("round %d: %d shells won, want exactly 1", round, won)
		}
	}
}
