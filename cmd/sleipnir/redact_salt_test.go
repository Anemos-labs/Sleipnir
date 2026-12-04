package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The default redaction salt is made once, kept readable by its owner only, and the same for every later export.
func TestTheDefaultRedactionSaltIsMadeOnceAndKept(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	a, err := defaultRedactSalt(state)
	if err != nil || len(a) != 64 {
		t.Fatalf("salt %q, %v", a, err)
	}
	b, err := defaultRedactSalt(state)
	if err != nil || b != a {
		t.Fatalf("second salt %q, %v; want the first", b, err)
	}
	fi, err := os.Stat(filepath.Join(state, "redact-salt"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the salt file: %v %v", fi.Mode(), err)
	}
	if err := os.WriteFile(filepath.Join(state, "redact-salt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultRedactSalt(state); err == nil {
		t.Error("a file that is no salt was used as one")
	}
}
