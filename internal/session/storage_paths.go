package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// WorktreesDir is the directory the worktrees of every session live under (a child agent's, in <id>/ of its session): <state>/worktrees, <state> being $SLEIPNIR_HOME,
// else ~/.sleipnir under home (the current user's home directory when home is empty).
func WorktreesDir(home string) string { return filepath.Join(StateRoot(home), "worktrees") }

// legacyWorktreesDir is where the worktrees were kept before they moved into the data directory: <cache>/sleipnir/worktrees, <cache>
// being the platform's per-user cache directory for the real home directory ($XDG_CACHE_HOME or ~/.cache on Linux) and <home>/.cache
// for another. Trees found there still belong to their sessions: those sessions resume with them in place, and the storage cleanup
// releases them as it does the others. "" when it is the same directory as WorktreesDir.
func legacyWorktreesDir(home string) string {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	cache := filepath.Join(home, ".cache")
	if h, err := os.UserHomeDir(); err == nil && home != "" && samePathLoose(h, home) {
		if c, err := os.UserCacheDir(); err == nil && c != "" {
			cache = c
		}
	}
	dir := filepath.Join(cache, "sleipnir", "worktrees")
	if samePathLoose(dir, WorktreesDir(home)) {
		return ""
	}
	return dir
}

// isolationRecord is the worktree record a stored session's log may hold (its "session.isolation" event): the checkout, base and
// branch namespace of the trees it kept under WorktreesDir. The storage cleanup and RemoveStoredSession release those trees by it.
type isolationRecord struct {
	Version int    `json:"version"`
	Root    string `json:"root"`
	Cwd     string `json:"cwd"`
	Dir     string `json:"dir"`
	Prefix  string `json:"prefix"`
	Base    string `json:"base"`
	Commit  bool   `json:"commit"`
	Branch  string `json:"branch"`
}

const isolationEvent = "session.isolation"

// readIsolation reads a stored session's worktree record strictly (nil when it has none). A corrupt log or unsupported version cannot
// authorize modifying a previous session's worktrees.
func readIsolation(dir string) (*isolationRecord, error) {
	var record *isolationRecord
	err := events.Scan(filepath.Join(dir, "events.jsonl"), func(e events.Event) error {
		if e.Type == isolationEvent {
			var rec isolationRecord
			if err := json.Unmarshal(e.Data, &rec); err != nil {
				return err
			}
			if rec.Version != 1 || rec.Base == "" || rec.Root == "" || rec.Cwd == "" || rec.Dir == "" || rec.Prefix == "" {
				return errors.New("unsupported or incomplete isolation recovery record")
			}
			if record != nil && *record != rec {
				return errors.New("conflicting isolation recovery records")
			}
			record = &rec
		}
		return nil
	})
	return record, err
}

// evalLoose resolves symlinks in the longest existing prefix of p and appends the
// rest, so it works for paths that do not exist yet.
func evalLoose(p string) string {
	p = filepath.Clean(p)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(evalLoose(parent), filepath.Base(p))
}

// samePathLoose compares paths after best-effort canonicalization by evalLoose.
func samePathLoose(a, b string) bool { return evalLoose(a) == evalLoose(b) }

// inside reports whether p is dir or lies under it.
func inside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	return rel == "." || filepath.IsLocal(rel)
}
