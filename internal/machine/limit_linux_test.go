//go:build linux

package machine

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// A systemd that does not take OOMPolicy for a scope (before 253) gets the scope without it, still with the command's limit; one that
// starts no scope at all gives no hard limit, rather than a prefix every command would fail on.
func TestTheScopePrefixFitsTheSystemdThatRunsIt(t *testing.T) {
	newer := func(args []string) error { return nil }
	older := func(args []string) error {
		if slices.Contains(args, "OOMPolicy=continue") {
			return errors.New("Unknown assignment: OOMPolicy=continue")
		}
		return nil
	}
	none := func(args []string) error { return errors.New("Failed to connect to bus") }
	p, err := scopePrefix("systemd-run", 1<<30, newer)
	if err != nil || !slices.Contains(p, "OOMPolicy=continue") || p[len(p)-1] != "--" {
		t.Fatalf("systemd 253 and later: %q %v", p, err)
	}
	p, err = scopePrefix("systemd-run", 1<<30, older)
	if err != nil || slices.Contains(p, "OOMPolicy=continue") || !strings.Contains(strings.Join(p, " "), "MemoryMax=1073741824") {
		t.Fatalf("systemd before 253: %q %v", p, err)
	}
	if p, err = scopePrefix("systemd-run", 1<<30, none); err == nil || p != nil {
		t.Fatalf("no scope: %q %v", p, err)
	}
}
