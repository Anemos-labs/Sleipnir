//go:build linux

package machine

import (
	"errors"
	"slices"
	"strconv"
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

// The shared slice keeps a lower ceiling another process set: asked for 56 GiB where 32 is held, the set-up writes 32 back and the
// command limit is 16; where the slice has none ("infinity") or a higher one, the ceiling asked for is written.
func TestTheSliceKeepsALowerCeilingAnotherProcessSet(t *testing.T) {
	for _, tc := range []struct {
		name, current string
		want, held    int64
	}{
		{"lower held", "34359738368\n", 56 << 30, 32 << 30},
		{"none", "infinity\n", 56 << 30, 56 << 30},
		{"higher held", "68719476736\n", 56 << 30, 56 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var set []string
			held, err := setSliceCeiling(tc.want, func(args ...string) ([]byte, error) {
				switch args[0] {
				case "show":
					return []byte(tc.current), nil
				case "set-property":
					set = args
				}
				return nil, nil
			})
			if err != nil || held != tc.held {
				t.Fatalf("held %d GiB, want %d: %v", held>>30, tc.held>>30, err)
			}
			if !slices.Contains(set, "MemoryMax="+strconv.FormatInt(tc.held, 10)) || !slices.Contains(set, "MemorySwapMax=0") {
				t.Errorf("written %q", set)
			}
			if p, _ := scopePrefix("systemd-run", held/2, func([]string) error { return nil }); !slices.Contains(p, "MemoryMax="+strconv.FormatInt(tc.held/2, 10)) {
				t.Errorf("the command limit is not half of the held ceiling: %q", p)
			}
		})
	}
	if _, err := setSliceCeiling(1<<30, func(args ...string) ([]byte, error) {
		if args[0] == "set-property" {
			return []byte("Access denied"), errors.New("exit status 1")
		}
		return nil, errors.New("no unit")
	}); err == nil {
		t.Error("a manager that refuses the ceiling gives no hard limit")
	}
}
